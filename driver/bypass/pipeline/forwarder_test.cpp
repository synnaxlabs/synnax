// Copyright 2027 Synnax Labs, Inc.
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
#include <fstream>
#include <functional>
#include <future>
#include <latch>
#include <limits>
#include <map>
#include <mutex>
#include <numeric>
#include <optional>
#include <set>
#include <sstream>
#include <string>
#include <string_view>
#include <thread>
#include <tuple>
#include <type_traits>
#include <utility>

#include "gtest/gtest.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/fs/file.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/unit/unit.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bypass/pipeline/forwarder.h"
#include "driver/control/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::bypass::pipeline {
namespace {
/// @brief what the writer of a task tells about its subject.
const auto TASK = control::testutil::writer_subject({.key = "task", .name = "task"});

/// @brief the most that a spec waits for an event. It is far above any slow disk or
/// runner, so only a stall reaches it, and it ends well before the Bazel test timeout.
constexpr std::chrono::seconds AWAIT_LIMIT{120};

/// @returns the message of a spec that waited AWAIT_LIMIT for what.
std::string timed_out(const std::string_view what) {
    std::stringstream ss;
    ss << "timed out after " << AWAIT_LIMIT.count() << " s waiting for " << what;
    return ss.str();
}

/// @brief true for an integer type that std::cmp_equal takes.
template<typename T>
constexpr bool is_count = std::is_integral_v<T> && !std::is_same_v<T, bool>;

/// @returns true when a equals b, with integers of mixed signs compared by value.
template<typename A, typename B>
bool same(const A &a, const B &b) {
    if constexpr (is_count<A> && is_count<B>)
        return std::cmp_equal(a, b);
    else
        return a == b;
}

/// @returns true when a is at least b, with integers of mixed signs compared by
/// value.
template<typename A, typename B>
bool at_least(const A &a, const B &b) {
    if constexpr (is_count<A> && is_count<B>)
        return std::cmp_greater_equal(a, b);
    else
        return a >= b;
}

/// @brief waits until done returns true. A stall fails after AWAIT_LIMIT with a
/// message that names what the spec waited for.
[[nodiscard]] ::testing::AssertionResult
awaited(const std::function<bool()> &done, const std::string_view what) {
    return x::testutil::eventually(
        done,
        [what] { return timed_out(what); },
        AWAIT_LIMIT,
        std::chrono::milliseconds(1)
    );
}

/// @brief asserts that the condition comes to hold before AWAIT_LIMIT. The message of
/// a stall names the condition.
#define ASSERT_AWAITED(...)                                                            \
    ASSERT_TRUE(awaited([&] { return __VA_ARGS__; }, #__VA_ARGS__))

/// @brief asserts that a comes to equal b before AWAIT_LIMIT. The message of a stall
/// names both.
#define ASSERT_AWAITED_SAME(a, b)                                                      \
    ASSERT_TRUE(awaited([&] { return same(a, b); }, #a " == " #b))

/// @brief asserts that a comes to be at least b before AWAIT_LIMIT. The message of a
/// stall names both.
#define ASSERT_AWAITED_AT_LEAST(a, b)                                                  \
    ASSERT_TRUE(awaited([&] { return at_least(a, b); }, #a " >= " #b))

/// @brief bounds a loop that writes until the Core shows progress. It does not sleep
/// between checks, so the loop keeps its write rate.
class Deadline {
    const std::chrono::steady_clock::time_point
        start = std::chrono::steady_clock::now();
    const std::string_view what;

public:
    explicit Deadline(const std::string_view what): what(what) {}

    /// @returns a failure that names what once AWAIT_LIMIT has passed.
    [[nodiscard]] ::testing::AssertionResult check() const {
        if (std::chrono::steady_clock::now() - this->start < AWAIT_LIMIT)
            return ::testing::AssertionSuccess();
        return ::testing::AssertionFailure() << timed_out(this->what);
    }
};

x::telem::Frame frame(const float value) {
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(value));
    return fr;
}

/// @returns the start of the time range of stamped(value).
x::telem::Timestamp stamp(const float value) {
    return x::telem::Timestamp(static_cast<std::int64_t>(value) + 1);
}

/// @brief moves the segment at path aside and puts a directory in its place, so each
/// open of the segment fails, also for root.
void hide_segment(const std::filesystem::path &path) {
    std::filesystem::rename(path, path.string() + ".hidden");
    std::filesystem::create_directory(path);
}

/// @brief moves a segment that hide_segment moved aside back to path, if it did.
void restore_segment(const std::filesystem::path &path) {
    std::error_code ec;
    if (!std::filesystem::is_directory(path, ec)) return;
    std::filesystem::remove(path, ec);
    std::filesystem::rename(path.string() + ".hidden", path, ec);
}

/// @returns frame(value) with a time range that starts at stamp(value).
x::telem::Frame stamped(const float value) {
    auto series = x::telem::Series(value);
    series.time_range = {stamp(value), stamp(value) + x::telem::TimeSpan(1)};
    x::telem::Frame fr;
    fr.emplace(1, std::move(series));
    return fr;
}

/// @returns stamped(value) with stamp(value) as the time of time group 0.
x::telem::Frame timed(const float value) {
    auto fr = stamped(value);
    fr.emplace_time(0, x::telem::Series(std::vector{stamp(value)}));
    return fr;
}

/// @brief opens Core writers that take a frame only once the test allows it.
class GatedFactory final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    /// @brief notified when a write starts and when a writer is cancelled.
    std::condition_variable progressed;
    size_t credits = 0;
    /// @brief true once a write takes no credit.
    bool ungated = false;
    bool unreachable = false;
    /// @brief the error of each write, commit and open once the Core is lost.
    x::errors::Error loss = freighter::UNREACHABLE;
    bool canceled_writer = false;
    bool refused_since_commit = false;

    class Writer final : public ::driver::pipeline::Writer {
        GatedFactory &factory;
        /// @brief a write of a value the factory holds, which the next commit refuses.
        bool overlap = false;
        /// @brief with auto_commit, the writes after an overlap that return no error
        /// though the Core keeps none of them.
        size_t late = 0;
        /// @brief the error of a failed commit. As with the client, close returns it.
        x::errors::Error close_err;
        /// @brief the size of values at the last commit. A failed commit drops the
        /// values after it, as the Core keeps no write after a failed commit.
        size_t committed_size;
        /// @brief true for a synnax::framer::PersistOnly writer, whose claim covers
        /// only its own frames.
        const bool bounded;
        bool closed = false;
        /// @brief true once a write since the last commit found the disk full.
        bool unstored = false;
        /// @brief the unstored of the last commit.
        bool last_unsaved = false;

        void release() {
            if (this->closed) return;
            this->closed = true;
            std::lock_guard lock(this->factory.mu);
            if (!this->bounded)
                this->factory.open_writers--;
            else
                this->factory.open_backlogs--;
        }

    public:
        explicit Writer(GatedFactory &factory, const bool bounded):
            factory(factory), committed_size(factory.values.size()), bounded(bounded) {}

        ~Writer() override { this->release(); }

        x::errors::Error write(const x::telem::Frame &fr) override {
            // Models a Core that takes time to store each persist only frame.
            if (this->bounded)
                if (const auto delay = this->factory.persist_delay.load(); delay > 0)
                    std::this_thread::sleep_for(std::chrono::nanoseconds(delay));
            std::unique_lock lock(this->factory.mu);
            this->factory.started++;
            this->factory.progressed.notify_all();
            this->factory.cv.wait(lock, [this] {
                return this->factory.credits > 0 || this->factory.ungated ||
                       this->factory.unreachable;
            });
            if (this->factory.unreachable) return this->factory.loss;
            if (!this->factory.ungated) this->factory.credits--;
            if (!this->bounded && this->factory.lose_next_write.exchange(false)) {
                this->factory.unreachable = true;
                this->factory.loss = freighter::UNREACHABLE;
                return x::errors::NIL;
            }
            if (this->overlap && this->factory.auto_commit) {
                if (this->late > 0) {
                    this->late--;
                    return x::errors::NIL;
                }
                this->close_err = x::errors::Error(x::errors::OVERLAP, "");
                return this->close_err;
            }
            if (this->factory.refuse_writes) {
                // As on the Core, the write returns no error, and the next commit
                // reports it.
                this->factory.refused_since_commit = true;
                this->factory.refused++;
                return x::errors::NIL;
            }
            if (fr.series->at(0).size() > this->factory.max_samples) {
                this->close_err = freighter::RESOURCE_EXHAUSTED;
                auto &values = this->factory.values;
                this->factory.written -= values.size() - this->committed_size;
                values.resize(this->committed_size);
                return this->close_err;
            }
            const auto value = fr.at<float>(1, 0);
            if (this->factory.disk_full) {
                if (this->bounded) {
                    this->factory.disk_full_writes++;
                    if (--this->factory.disk_full_left == 0)
                        this->factory.disk_full = false;
                    this->close_err = synnax::errors::DISK_FULL;
                    return this->close_err;
                }
                this->unstored = true;
                this->factory.streamed.push_back(value);
                this->factory.streamed_count++;
                return x::errors::NIL;
            }
            if (std::ranges::find(this->factory.values, value) !=
                this->factory.values.end()) {
                this->overlap = true;
                this->late = this->factory.overlap_late;
                return x::errors::NIL;
            }
            this->factory.values.push_back(value);
            if (this->bounded)
                this->factory.persisted.push_back(value);
            else
                this->factory.most_uncommitted = std::max(
                    this->factory.most_uncommitted.load(),
                    ++this->factory.uncommitted
                );
            this->factory.written++;
            auto &lose = this->bounded ? this->factory.lose_after_next_persist
                                       : this->factory.lose_after_next_write;
            if (lose.exchange(false)) {
                this->factory.unreachable = true;
                this->factory.loss = freighter::UNREACHABLE;
            }
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error
        set_authority(const ::driver::pipeline::Authorities &) override {
            std::lock_guard lock(this->factory.mu);
            this->factory.values.push_back(AUTHORITY_MARK);
            return x::errors::NIL;
        }

        void cancel() override {
            std::lock_guard lock(this->factory.mu);
            this->factory.canceled_writer = true;
            this->factory.progressed.notify_all();
        }

        [[nodiscard]] bool unsaved() const override { return this->last_unsaved; }

        [[nodiscard]] x::errors::Error commit() override {
            std::lock_guard lock(this->factory.mu);
            this->last_unsaved = std::exchange(this->unstored, false);
            this->factory.commits++;
            if (!this->bounded) {
                if (this->factory.live_commits < this->factory.slow_commits)
                    this->factory.commit_clock += this->factory.commit_time;
                this->factory.commit_sizes.push_back(this->factory.uncommitted);
                this->factory.uncommitted = 0;
                if (this->factory.live_commits + 1 == this->factory.lose_at_commit) {
                    this->factory.unreachable = true;
                    this->factory.loss = freighter::UNREACHABLE;
                }
                this->factory.live_commits++;
            }
            if (this->factory.unreachable) return this->factory.loss;
            const auto &since = this->factory.values;
            const auto held_value = std::any_of(
                since.begin() + static_cast<std::ptrdiff_t>(this->committed_size),
                since.end(),
                [this](const float v) {
                    const auto &range = this->factory.held_values;
                    return range && v >= range->first && v <= range->second;
                }
            );
            if (this->bounded && (this->factory.held_range || held_value) &&
                this->factory.values.size() > this->committed_size) {
                // As on the Core, a refused commit keeps none of its writes.
                auto &values = this->factory.values;
                auto &persisted = this->factory.persisted;
                const auto lost = values.size() - this->committed_size;
                this->factory.written -= lost;
                values.resize(this->committed_size);
                persisted.resize(persisted.size() - std::min(lost, persisted.size()));
                this->factory.held_commits++;
                return x::errors::Error(x::errors::HELD_WRITE, "");
            }
            if (this->overlap) {
                this->close_err = x::errors::Error(x::errors::OVERLAP, "");
                auto &values = this->factory.values;
                if (values.size() > this->committed_size) {
                    const auto lost = values.size() - this->committed_size;
                    this->factory.written -= lost;
                    values.resize(this->committed_size);
                    if (this->bounded) {
                        auto &persisted = this->factory.persisted;
                        persisted.resize(
                            persisted.size() - std::min(lost, persisted.size())
                        );
                    }
                }
                return this->close_err;
            }
            this->committed_size = this->factory.values.size();
            this->factory.committed = this->factory.values.size();
            const bool refused = this->factory.refused_since_commit;
            this->factory.refused_since_commit = false;
            if (this->factory.uncontrolled || refused)
                return x::errors::Error(x::errors::UNAUTHORIZED, "");
            return x::errors::NIL;
        }

        x::errors::Error close() override {
            this->release();
            return this->close_err;
        }
    };

public:
    /// @brief the value that written_values holds for an authority change.
    static constexpr float AUTHORITY_MARK = -1;

    /// @brief the writes that began, including one that waits.
    std::atomic<size_t> started = 0;
    std::atomic<size_t> written = 0;
    /// @brief the number of written_values at the last commit.
    std::atomic<size_t> committed = 0;
    /// @brief makes each commit report that the writer lacked control.
    std::atomic<bool> uncontrolled = false;
    /// @brief makes each write leave out its frame for lack of control.
    std::atomic<bool> refuse_writes = false;
    /// @brief makes a write report the overlap of an earlier write, as a writer with
    /// auto-commit does.
    std::atomic<bool> auto_commit = false;
    /// @brief with auto_commit, the writes after an overlap that return no error before
    /// one reports it, as the client reports a Core error at a later write.
    std::atomic<size_t> overlap_late = 0;
    /// @brief the writes that left out their frame for lack of control.
    std::atomic<size_t> refused = 0;
    /// @brief makes live writers stream and not store each frame, and fails each write
    /// of a synnax::framer::PersistOnly writer, as a Core with a full disk does.
    std::atomic<bool> disk_full = false;
    /// @brief the frames that live writers streamed while disk_full was set.
    std::atomic<size_t> streamed_count = 0;
    /// @brief the writes that failed for disk_full.
    std::atomic<size_t> disk_full_writes = 0;
    /// @brief the writes that fail for disk_full before the disk has room again.
    std::atomic<size_t> disk_full_left = std::numeric_limits<size_t>::max();
    /// @brief makes each commit of a synnax::framer::PersistOnly writer fail as a
    /// commit into a time range that another writer holds.
    std::atomic<bool> held_range = false;
    /// @brief the lowest and highest value of the frames in a time range that another
    /// writer holds. A commit of a synnax::framer::PersistOnly writer that holds one of
    /// them fails as held.
    std::optional<std::pair<float, float>> held_values;
    /// @brief the most samples that a series of a frame can have. As with gRPC, a
    /// longer one ends the writer, which keeps none of its writes since the last
    /// commit.
    size_t max_samples = std::numeric_limits<size_t>::max();
    /// @brief the commits that failed for held_range or held_values.
    std::atomic<size_t> held_commits = 0;
    /// @brief the nanoseconds that each write of a synnax::framer::PersistOnly writer
    /// takes.
    std::atomic<std::int64_t> persist_delay = 0;
    /// @brief the commits of all writers.
    std::atomic<size_t> commits = 0;
    /// @brief makes each open of a synnax::framer::PersistOnly writer fail as held.
    std::atomic<bool> held_opens = false;
    /// @brief the opens that failed for held_opens.
    std::atomic<size_t> held_open_count = 0;
    /// @brief the commits of writers that are not synnax::framer::PersistOnly.
    std::atomic<size_t> live_commits = 0;
    /// @brief the frames that writers that are not synnax::framer::PersistOnly wrote
    /// since their last commit, and the most of them before a commit.
    size_t uncommitted = 0;
    std::atomic<size_t> most_uncommitted = 0;
    /// @brief the nanoseconds that each commit of a writer that is not
    /// synnax::framer::PersistOnly takes on commit_clock, which nothing else moves.
    std::atomic<std::int64_t> commit_time = 0;
    std::atomic<std::int64_t> commit_clock = 0;
    /// @brief the live commits that take commit_time, before later ones take none.
    std::atomic<size_t> slow_commits = std::numeric_limits<size_t>::max();
    /// @brief loses the Core at the live commit with this count, from 1. 0 never loses
    /// it.
    std::atomic<size_t> lose_at_commit = 0;
    /// @brief the frames of each live commit. Read it only after the forwarder closes.
    std::vector<size_t> commit_sizes;
    /// @brief fails each open at authority 0 as unreachable.
    std::atomic<bool> fail_checks = false;
    /// @brief makes each check open wait until its canceler ends it.
    std::atomic<bool> block_checks = false;
    /// @brief the check opens that wait.
    std::atomic<size_t> blocked_checks = 0;

    /// @brief ends the check opens that wait, and keeps later ones from waiting.
    void release_checks() {
        this->block_checks = false;
        { std::lock_guard lock(this->mu); }
        this->cv.notify_all();
    }

    /// @brief makes each open of a live writer wait until release_opens().
    std::atomic<bool> hold_opens = false;
    /// @brief loses the Core at the open of the live writer with this count, from 1.
    /// 0 never loses it.
    std::atomic<size_t> lose_at_open = 0;
    /// @brief makes the next write of a live writer return no error and store nothing,
    /// then loses the Core, as when the Core shuts down with the frame on the wire.
    std::atomic<bool> lose_next_write = false;
    /// @brief makes the next write of a live writer store its frame, then loses the
    /// Core before a commit confirms it.
    std::atomic<bool> lose_after_next_write = false;
    /// @brief lose_after_next_write for a synnax::framer::PersistOnly writer.
    std::atomic<bool> lose_after_next_persist = false;

    /// @returns a ReadTimes that reads stamp(v) of each value v that the Core holds.
    ReadTimes read_times() {
        return [this](
                   const spool::ChannelBounds &bounds,
                   const std::unordered_map<std::uint32_t, x::telem::DataType> &,
                   const std::shared_ptr<freighter::Canceler> &
               ) {
            std::lock_guard lock(this->mu);
            spool::StoredTimes stored;
            for (const auto &[channel, range]: bounds) {
                auto &times = stored[channel];
                for (const auto v: this->values)
                    if (const auto t = stamp(v); t >= range.start && t < range.end)
                        times.push_back(t);
                std::ranges::sort(times);
            }
            return std::pair{stored, x::errors::NIL};
        };
    }

    /// @brief ends the opens that hold_opens holds, and keeps later ones from waiting.
    void release_opens() {
        this->hold_opens = false;
        { std::lock_guard lock(this->mu); }
        this->cv.notify_all();
    }

    /// @brief the synnax::framer::PersistOnly writers that are open.
    std::atomic<size_t> open_backlogs = 0;
    /// @brief the opens that failed once the Core was lost.
    std::atomic<size_t> failed_opens = 0;

    /// @returns the values of the written frames, in order.
    std::vector<float> written_values() {
        std::lock_guard lock(this->mu);
        return this->values;
    }

    /// @returns the values of the frames that live writers streamed while disk_full was
    /// set, in order.
    std::vector<float> streamed_values() {
        std::lock_guard lock(this->mu);
        return this->streamed;
    }

    /// @returns the start of the config of each writer that opened, in order, except
    /// for the synnax::framer::PersistOnly writers that persisted() records.
    std::vector<x::telem::Timestamp> starts() {
        std::lock_guard lock(this->mu);
        return this->opened_starts;
    }

    /// @returns the values that synnax::framer::PersistOnly writers wrote, in order.
    std::vector<float> persisted_values() {
        std::lock_guard lock(this->mu);
        return this->persisted;
    }

    /// @returns the start of each synnax::framer::PersistOnly writer that opened at an
    /// authority other than 0, in order.
    std::vector<x::telem::Timestamp> persisted_starts() {
        std::lock_guard lock(this->mu);
        return this->opened_persisted_starts;
    }

    /// @returns the authorities of the config of each writer that opened, in order.
    std::vector<std::vector<x::control::Authority>> authorities() {
        std::lock_guard lock(this->mu);
        return this->opened_authorities;
    }

private:
    std::vector<float> values;
    std::vector<float> persisted;
    std::vector<float> streamed;
    std::vector<x::telem::Timestamp> opened_persisted_starts;
    std::vector<x::telem::Timestamp> opened_starts;
    std::vector<std::vector<x::control::Authority>> opened_authorities;
    x::telem::Timestamp held_end = x::telem::Timestamp(0);
    /// @brief the start of the time range that the Core holds, so an open before it
    /// does not overlap.
    x::telem::Timestamp held_start = x::telem::Timestamp(0);
    /// @brief the writers that are open. As in Cesium, an open while another writer
    /// is open joins its claim, so the Core does not check it for an overlap. A
    /// synnax::framer::PersistOnly writer claims only its own frames, so it joins no
    /// claim and is not counted.
    size_t open_writers = 0;
    /// @brief the opens of live writers.
    size_t live_opens = 0;

public:
    void allow(const size_t frames) {
        {
            std::lock_guard lock(this->mu);
            this->credits += frames;
        }
        this->cv.notify_all();
    }

    /// @brief allows every write from now on. A spec that holds a range needs it,
    /// since the forwarder sends the held frames again until the hold ends.
    void allow_all() {
        {
            std::lock_guard lock(this->mu);
            this->ungated = true;
        }
        this->cv.notify_all();
    }

    /// @returns true when the forwarder cancelled a writer.
    bool cancelled() {
        std::lock_guard lock(this->mu);
        return this->canceled_writer;
    }

    /// @brief waits until writes writes have started. It has no time limit, so the
    /// order of the writes, not the speed of the machine, decides a spec.
    void await_started(const size_t writes) {
        std::unique_lock lock(this->mu);
        this->progressed.wait(lock, [&] { return this->started.load() >= writes; });
    }

    /// @brief waits until the forwarder cancels a writer, with no time limit.
    void await_cancelled() {
        std::unique_lock lock(this->mu);
        this->progressed.wait(lock, [this] { return this->canceled_writer; });
    }

    /// @brief fails the write that waits and every later open with err.
    void lose(const x::errors::Error &err = freighter::UNREACHABLE) {
        {
            std::lock_guard lock(this->mu);
            this->unreachable = true;
            this->loss = err;
        }
        this->cv.notify_all();
    }

    /// @brief lets later opens reach the Core again after lose().
    void restore() {
        std::lock_guard lock(this->mu);
        this->unreachable = false;
    }

    /// @brief makes the Core hold the frames of values, which end at end. An open
    /// that starts at or before end then fails as an overlap.
    void hold(const std::vector<float> &held, const x::telem::Timestamp end) {
        std::lock_guard lock(this->mu);
        this->values.insert(this->values.end(), held.begin(), held.end());
        this->held_end = end;
    }

    /// @brief makes the Core hold the time range from start to end, so an open in it
    /// fails as an overlap, without frames that a commit refuses.
    void hold_range(const x::telem::Timestamp start, const x::telem::Timestamp end) {
        std::lock_guard lock(this->mu);
        this->held_start = start;
        this->held_end = end;
    }

    /// @brief the opens that failed as an overlap of held frames.
    std::atomic<size_t> overlapped_opens = 0;
    /// @brief the opens of live writers that leave out late samples.
    std::atomic<size_t> late_opens = 0;
    /// @brief the config of each check that a held search opened, in order.
    std::vector<synnax::framer::WriterConfig> check_configs;

    /// @returns the config of each check that a held search opened, in order.
    std::vector<synnax::framer::WriterConfig> checks() {
        std::lock_guard lock(this->mu);
        return this->check_configs;
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        const bool check = config.authorities == std::vector<x::control::Authority>{0};
        if (this->block_checks && check) {
            auto ended = std::make_shared<std::atomic<bool>>(false);
            const auto hold = canceler->hold([this, ended] {
                *ended = true;
                { std::lock_guard lock(this->mu); }
                this->cv.notify_all();
            });
            if (!hold) return {nullptr, x::errors::CANCELLED};
            std::unique_lock lock(this->mu);
            this->blocked_checks++;
            this->cv.wait(lock, [this, &ended] {
                return ended->load() || !this->block_checks;
            });
            return {nullptr, x::errors::CANCELLED};
        }
        const bool bounded = config.mode == synnax::framer::PersistOnly;
        std::unique_lock lock(this->mu);
        // As on the Core, a writer that only persists cannot leave samples out.
        if (bounded && config.on_late)
            return {nullptr, x::errors::Error(x::errors::VALIDATION, "")};
        if (!bounded && config.on_late) this->late_opens++;
        if (!bounded && !check) {
            this->cv.wait(lock, [this] { return !this->hold_opens; });
            if (++this->live_opens == this->lose_at_open) this->unreachable = true;
        }
        if (this->unreachable) {
            this->failed_opens++;
            return {nullptr, this->loss};
        }
        if (check) this->check_configs.push_back(config);
        if (this->fail_checks &&
            config.authorities == std::vector<x::control::Authority>{0})
            return {nullptr, freighter::UNREACHABLE};
        if (bounded && this->held_opens) {
            this->held_open_count++;
            return {nullptr, x::errors::Error(x::errors::HELD, "")};
        }
        if ((bounded || this->open_writers == 0) &&
            config.start != x::telem::Timestamp(0) &&
            config.start >= this->held_start && config.start <= this->held_end) {
            this->overlapped_opens++;
            return {nullptr, x::errors::Error(x::errors::OVERLAP, "")};
        }
        if (bounded && !check)
            this->opened_persisted_starts.push_back(config.start);
        else {
            this->opened_starts.push_back(config.start);
            this->opened_authorities.push_back(config.authorities);
        }
        if (!bounded)
            this->open_writers++;
        else
            this->open_backlogs++;
        return {std::make_unique<Writer>(*this, bounded), x::errors::NIL};
    }
};

/// @brief opens one Core writer that starts commits and answers each one only when the
/// test says so, from the thread of wait() as the client does. Later opens find the
/// Core unreachable.
class LateAnswerFactory final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    std::vector<std::function<void()>> waiting;
    size_t allowed = 0;
    bool lost = false;
    bool closed = false;
    bool opened = false;

    class Writer final : public ::driver::pipeline::Writer {
        LateAnswerFactory &factory;

    public:
        explicit Writer(LateAnswerFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            std::lock_guard lock(this->factory.mu);
            if (this->factory.lost) return freighter::UNREACHABLE;
            this->factory.written++;
            return x::errors::NIL;
        }

        x::errors::Error start_commit(const std::function<void()> &on_commit) override {
            std::lock_guard lock(this->factory.mu);
            this->factory.waiting.push_back(on_commit);
            this->factory.written_at_commit = this->factory.written.load();
            this->factory.commits++;
            return x::errors::NIL;
        }

        x::errors::Error close() override {
            std::lock_guard lock(this->factory.mu);
            this->factory.closed = true;
            this->factory.cv.notify_all();
            return this->factory.lost ? freighter::UNREACHABLE : x::errors::NIL;
        }

        bool wait() override {
            size_t next = 0;
            std::unique_lock lock(this->factory.mu);
            while (true) {
                this->factory.cv.wait(lock, [&] {
                    return next < this->factory.allowed || this->factory.lost ||
                           this->factory.closed;
                });
                if (next >= this->factory.allowed) return true;
                const auto on_commit = this->factory.waiting.at(next++);
                lock.unlock();
                on_commit();
                lock.lock();
            }
        }
    };

public:
    std::atomic<size_t> written = 0;
    std::atomic<size_t> commits = 0;
    /// @brief the frames written before the last commit.
    std::atomic<size_t> written_at_commit = 0;

    /// @brief answers the next answers commits, and then ends the stream when lose is
    /// true.
    void answer(const size_t answers, const bool lose = false) {
        {
            std::lock_guard lock(this->mu);
            this->allowed += answers;
            this->lost = lose;
        }
        this->cv.notify_all();
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        std::lock_guard lock(this->mu);
        if (std::exchange(this->opened, true)) return {nullptr, freighter::UNREACHABLE};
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

/// @returns true once warnings holds message, with a description that contains
/// detail.
bool warned(
    const Warnings &warnings,
    const std::string &message,
    const std::string_view detail = ""
) {
    return std::ranges::any_of(warnings.snapshot(), [&](const auto &w) {
        return w.first == message && w.second.contains(detail);
    });
}

/// @returns true once the forwarder shows that another writer holds an outage. The
/// forwarder reads the start of the hold from its clock before it shows this.
bool waits_for_writer(const std::shared_ptr<Warnings> &warnings) {
    const auto shown = warnings->snapshot();
    return !shown.empty() && shown.back().first == "Waiting for another writer";
}

constexpr size_t FRAME_SIZE = FRAME_OVERHEAD + SERIES_OVERHEAD + sizeof(float);

/// @brief a drain timeout short enough that a stop against an unreachable Core ends
/// soon, since the forwarder tries the Core until the timeout passes.
const x::telem::TimeSpan SHORT_DRAIN = 10 * x::telem::MILLISECOND;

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
    ASSERT_AWAITED_SAME(server->writes->size(), 1);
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
    ASSERT_AWAITED_SAME(warnings->size(), 1);
    EXPECT_EQ(warnings->at(0).first, "Falling behind the Core");
    server->allow(2);
    ASSERT_AWAITED_SAME(warnings->size(), 2);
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
        ASSERT_AWAITED_SAME(server->written.load(), static_cast<size_t>(i + 1));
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
    ASSERT_AWAITED(warned(*warnings, "Falling behind the Core"));
    server->allow(2);
    ASSERT_AWAITED_SAME(warnings->snapshot().back().first, "");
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
    ASSERT_AWAITED_SAME(server->writes->size(), 3);
    x::telem::Frame two;
    two.emplace(2, x::telem::Series(20.0f));
    two.emplace(1, x::telem::Series(10.0f));
    for (int i = 0; i < 3; i++) {
        const auto &fr = two;
        ASSERT_NIL(forwarder.write(fr));
    }
    ASSERT_AWAITED_SAME(server->writes->size(), 6);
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

/// @brief it should swap a frame that it takes for one that went to the Core, with the
/// old series of that one, and send each frame with only its own channels and data.
TEST(ForwarderTest, GivesBackSentFramesOnAMoveWrite) {
    const auto server = factory();
    // No frame goes to the Core before the first write returns, so that write has none
    // to give back.
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    // A commit after each frame confirms that the Core took it.
    Forwarder forwarder(server, {.channels = {1, 2}}, {.commit_frames = 1});
    auto fr = frame(0);
    const auto err = forwarder.write(fr);
    gate.set_value();
    ASSERT_NIL(err);
    ASSERT_EQ(fr.size(), 0);
    ASSERT_AWAITED_SAME(server->writes->size(), 1);
    // The forwarder thread gives back a sent frame after the Core confirms it, so a
    // write can come before that and get an empty frame.
    int written = 1;
    const auto write = [&] {
        fr.emplace(1, x::telem::Series(static_cast<float>(written)));
        fr.emplace(2, x::telem::Series(static_cast<float>(10 * written)));
        written++;
        EXPECT_NIL(forwarder.write(fr));
        const auto held = fr.size();
        fr.clear();
        return held > 0;
    };
    ASSERT_AWAITED(write());
    ASSERT_AWAITED(write());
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

/// @brief it should commit the live writer before the frames that wait for a commit
/// outgrow what a write reuses, so a write gets back a frame without a new one.
TEST(ForwarderTest, GivesBackSentFramesBeforeTheCommitInterval) {
    struct Case {
        std::function<x::telem::Frame(size_t)> make;
        size_t frames;
    };
    const std::vector<Case> cases{
        {[](const size_t i) { return frame(static_cast<float>(i)); }, 2048},
        {[](const size_t) {
             return x::telem::Frame(
                 1,
                 x::telem::Series(std::vector<float>(40000, 1.0f))
             );
         },
         32},
    };
    for (const auto &[make, frames]: cases) {
        const auto server = factory();
        Forwarder forwarder(
            server,
            {.channels = {1, 2}},
            {.commit_interval = x::telem::HOUR}
        );
        size_t written = 0;
        const auto write = [&] {
            auto fr = make(written++);
            EXPECT_NIL(forwarder.write(fr));
            return fr.channels != nullptr;
        };
        for (size_t i = 0; i < frames; i++)
            write();
        ASSERT_AWAITED(write());
        ASSERT_NIL(forwarder.close());
    }
}

/// @brief it should commit large live frames before they outgrow a share of a small
/// budget, as the budget does not count the frames that wait for a commit.
TEST(ForwarderTest, CommitsLargeFramesWithinAShareOfTheBudget) {
    const auto large = [](const size_t i) {
        return x::telem::Frame(
            1,
            x::telem::Series(std::vector<float>(40000, static_cast<float>(i)))
        );
    };
    for (const bool small: {false, true}) {
        const auto server = std::make_shared<GatedFactory>();
        server->allow(1000);
        ForwarderConfig cfg{.commit_interval = x::telem::HOUR};
        if (small) cfg.budget = std::make_shared<Budget>(size_t{8} * 1024 * 1024);
        Forwarder forwarder(server, {.channels = {1}}, cfg);
        for (size_t i = 0; i < 4; i++) {
            auto fr = large(i);
            ASSERT_NIL(forwarder.write(fr));
        }
        ASSERT_AWAITED_SAME(server->written.load(), 4);
        if (small) { ASSERT_AWAITED_SAME(server->live_commits.load(), 1); }
        ASSERT_NIL(forwarder.close());
        if (!small) { ASSERT_EQ(server->live_commits.load(), 0); }
    }
}

/// @brief writes n frames to forwarder.
void write_frames(Forwarder &forwarder, const size_t n) {
    for (size_t i = 0; i < n; i++) {
        auto fr = frame(static_cast<float>(i));
        ASSERT_NIL(forwarder.write(fr));
    }
}

/// @brief it should send frames while a commit is out, up to the bound of the next
/// commit, and go on once the Core answers.
TEST(ForwarderTest, SendsFramesWhileACommitIsOut) {
    const auto server = std::make_shared<LateAnswerFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1, 2}},
        {.commit_interval = x::telem::HOUR, .commit_frames = 3}
    );
    write_frames(forwarder, 3);
    ASSERT_AWAITED_SAME(server->commits.load(), 1);
    write_frames(forwarder, 2);
    ASSERT_AWAITED_SAME(server->written.load(), 5);
    ASSERT_EQ(server->commits.load(), 1);
    // The sixth frame reaches the bound, so the seventh waits for the answer.
    write_frames(forwarder, 1);
    ASSERT_AWAITED_SAME(server->written.load(), 6);
    write_frames(forwarder, 1);
    server->answer(1);
    ASSERT_AWAITED_SAME(server->written.load(), 7);
    ASSERT_EQ(server->commits.load(), 2);
    ASSERT_EQ(server->written_at_commit.load(), 6);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should take only the frames before a commit as confirmed by its answer,
/// also when the stream ends right after the answer, and none without an answer.
TEST(ForwarderTest, ConfirmsOnlyTheFramesBeforeTheCommit) {
    for (const size_t answers: {0, 1}) {
        const auto server = std::make_shared<LateAnswerFactory>();
        const auto budget = std::make_shared<Budget>(size_t{64} * 1024 * 1024);
        Forwarder forwarder(
            server,
            {.channels = {1, 2}},
            {.budget = budget, .commit_interval = x::telem::HOUR, .commit_frames = 3}
        );
        write_frames(forwarder, 3);
        ASSERT_AWAITED_SAME(server->commits.load(), 1);
        write_frames(forwarder, 2);
        ASSERT_AWAITED_SAME(server->written.load(), 5);
        server->answer(answers, true);
        ASSERT_AWAITED_SAME(forwarder.dropped().unconfirmed, 5 - 3 * answers);
        ASSERT_EQ(budget->held_sent(), 0);
        static_cast<void>(forwarder.close());
        ASSERT_EQ(forwarder.dropped().total(), 5 - 3 * answers);
    }
}

/// @brief it should stop its wait for the answer to a commit when the stream ends, and
/// take none of the frames before or after that commit as confirmed.
TEST(ForwarderTest, EndsTheWaitForAnAnswerWithTheStream) {
    const auto server = std::make_shared<LateAnswerFactory>();
    const auto budget = std::make_shared<Budget>(size_t{64} * 1024 * 1024);
    Forwarder forwarder(
        server,
        {.channels = {1, 2}},
        {.budget = budget, .commit_interval = x::telem::HOUR, .commit_frames = 3}
    );
    write_frames(forwarder, 3);
    ASSERT_AWAITED_SAME(server->commits.load(), 1);
    // The third frame after the commit reaches the bound, so the forwarder waits.
    write_frames(forwarder, 3);
    ASSERT_AWAITED_SAME(server->written.load(), 6);
    server->answer(0, true);
    ASSERT_AWAITED_SAME(forwarder.dropped().unconfirmed, 6);
    ASSERT_EQ(budget->held_sent(), 0);
    static_cast<void>(forwarder.close());
}

/// @brief it should give back the frames of a commit once the Core answers it, though
/// no frame comes after it.
TEST(ForwarderTest, ConfirmsAnAnswerWhileIdle) {
    const auto server = std::make_shared<LateAnswerFactory>();
    const auto budget = std::make_shared<Budget>(size_t{64} * 1024 * 1024);
    Forwarder forwarder(
        server,
        {.channels = {1, 2}},
        {.budget = budget, .commit_interval = x::telem::HOUR, .commit_frames = 2}
    );
    write_frames(forwarder, 2);
    ASSERT_AWAITED_SAME(server->commits.load(), 1);
    ASSERT_GT(budget->held_sent(), 0);
    server->answer(1);
    ASSERT_AWAITED_SAME(budget->held_sent(), 0);
    ASSERT_NIL(forwarder.close());
}

/// @returns a config whose clock only the live commits of server move.
ForwarderConfig on_commit_clock(const std::shared_ptr<GatedFactory> &server) {
    return {
        .commit_interval = x::telem::HOUR,
        .clock = [server] {
            return std::chrono::steady_clock::time_point(
                std::chrono::nanoseconds(server->commit_clock.load())
            );
        },
    };
}

/// @brief writes frames of 4 KB to a forwarder, each with a value of its own.
class LargeFrames {
    float next = 0;

public:
    /// @returns the frame that the write gives back, which holds none when empty.
    x::telem::Frame write(Forwarder &forwarder) {
        auto fr = x::telem::Frame(
            1,
            x::telem::Series(std::vector<float>(1000, this->next++))
        );
        EXPECT_NIL(forwarder.write(fr));
        return fr;
    }

    void write(Forwarder &forwarder, const size_t n) {
        for (size_t i = 0; i < n; i++)
            this->write(forwarder);
    }
};

/// @brief the frames of LargeFrames that reach 512 KB and 2 MB, and one more, as the
/// budget also counts what a frame holds beside its samples.
constexpr size_t FAST_COMMIT_FRAMES = size_t{512} * 1024 / 4000 + 1;
constexpr size_t SLOW_COMMIT_FRAMES = size_t{2048} * 1024 / 4000 + 1;
constexpr std::int64_t SLOW_COMMIT_TIME = 5 * x::telem::MILLISECOND.nanoseconds();

/// @brief it should commit within the bounds of the frames that wait for a commit
/// while it sends a large batch, as after a write that the Core held up.
TEST(ForwarderTest, CommitsWithinTheBoundsDuringALargeBatch) {
    const auto server = std::make_shared<GatedFactory>();
    const auto budget = std::make_shared<Budget>(size_t{64} * 1024 * 1024);
    // The clock moves, as the writes stop waiting for the held Core by it.
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget, .commit_interval = x::telem::HOUR}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    LargeFrames large;
    large.write(forwarder, 1);
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    constexpr size_t frames = 700;
    large.write(forwarder, frames);
    server->allow(1000);
    ASSERT_AWAITED_SAME(server->written.load(), frames + 1);
    ASSERT_LE(server->most_uncommitted.load(), SLOW_COMMIT_FRAMES);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(budget->used(), 0);
    ASSERT_EQ(budget->held_sent(), 0);
}

/// @brief it should send up to 2 MB between two commits while commits are slow, as a
/// commit stops its sends, and 512 KB again once they are fast.
TEST(ForwarderTest, CommitsLessOftenWhileCommitsAreSlow) {
    const auto server = std::make_shared<GatedFactory>();
    server->allow(10000);
    server->commit_time = SLOW_COMMIT_TIME;
    server->slow_commits = 2;
    Forwarder forwarder(server, {.channels = {1}}, on_commit_clock(server));
    LargeFrames().write(forwarder, 3 * SLOW_COMMIT_FRAMES);
    ASSERT_NIL(forwarder.close());
    // The forwarder learns from each commit how much to send before the next one.
    const auto &sizes = server->commit_sizes;
    ASSERT_GE(sizes.size(), 5);
    ASSERT_LE(sizes[0], FAST_COMMIT_FRAMES);
    for (const size_t i: {1, 2}) {
        ASSERT_GT(sizes[i], SLOW_COMMIT_FRAMES / 2);
        ASSERT_LE(sizes[i], SLOW_COMMIT_FRAMES);
    }
    ASSERT_LE(sizes[3], FAST_COMMIT_FRAMES);
}

/// @brief it should commit after 512 KB on a new Core writer, though the commits of the
/// last one were slow, also the one that failed.
TEST(ForwarderTest, CommitsSoonAfterAReopen) {
    const auto server = std::make_shared<GatedFactory>();
    server->allow(10000);
    server->commit_time = SLOW_COMMIT_TIME;
    server->lose_at_commit = 2;
    auto cfg = on_commit_clock(server);
    cfg.breaker = {.base_interval = x::telem::MILLISECOND};
    Forwarder forwarder(server, {.channels = {1}}, cfg);
    LargeFrames large;
    large.write(forwarder, FAST_COMMIT_FRAMES + SLOW_COMMIT_FRAMES);
    ASSERT_AWAITED_SAME(server->live_commits.load(), 2);
    server->restore();
    large.write(forwarder, SLOW_COMMIT_FRAMES);
    ASSERT_AWAITED_AT_LEAST(server->live_commits.load(), 3);
    ASSERT_NIL(forwarder.close());
    const auto &sizes = server->commit_sizes;
    ASSERT_GE(sizes.size(), 3);
    ASSERT_GT(sizes[1], SLOW_COMMIT_FRAMES / 2);
    ASSERT_GT(sizes[2], 0);
    ASSERT_LE(sizes[2], FAST_COMMIT_FRAMES);
}

/// @brief it should commit after 512 KB, also while commits are slow, once the frames
/// that all forwarders of a budget hold for a commit reach a share of it, so many fast
/// tasks keep a bound.
TEST(ForwarderTest, CommitsSoonerOnceAllForwardersReachTheShare) {
    // A share of 2 MB, of which a holds 1.6 MB.
    const auto budget = std::make_shared<Budget>(size_t{32} * 1024 * 1024);
    const auto first = std::make_shared<GatedFactory>();
    const auto second = std::make_shared<GatedFactory>();
    constexpr size_t held = 400;
    constexpr size_t frames = 500;
    first->commit_time = SLOW_COMMIT_TIME;
    second->commit_time = SLOW_COMMIT_TIME;
    first->allow(FAST_COMMIT_FRAMES + held);
    second->allow(1000);
    auto first_cfg = on_commit_clock(first);
    auto second_cfg = on_commit_clock(second);
    first_cfg.budget = budget;
    second_cfg.budget = budget;
    Forwarder a(first, {.channels = {1}}, first_cfg);
    Forwarder b(second, {.channels = {1}}, second_cfg);
    x::defer::defer release([&first] { first->allow(1000); });
    // a learns at its first commit that commits are slow. The write that waits for a
    // credit then shows that a decided not to commit.
    LargeFrames a_frames;
    a_frames.write(a, FAST_COMMIT_FRAMES + held + 1);
    ASSERT_AWAITED_SAME(first->started.load(), FAST_COMMIT_FRAMES + held + 1);
    ASSERT_EQ(first->live_commits.load(), 1);
    LargeFrames().write(b, frames);
    ASSERT_AWAITED_SAME(second->written.load(), frames);
    ASSERT_LE(second->most_uncommitted.load(), FAST_COMMIT_FRAMES);
    ASSERT_NIL(b.close());
    first->allow(1);
    ASSERT_NIL(a.close());
    ASSERT_EQ(budget->held_sent(), 0);
}

/// @brief it should give back each frame of a commit of 2 MB, so the task thread
/// allocates no frame while it sends the next one.
TEST(ForwarderTest, GivesBackEachFrameOfAFullCommit) {
    const auto server = std::make_shared<GatedFactory>();
    server->allow(10000);
    server->commit_time = SLOW_COMMIT_TIME;
    Forwarder forwarder(server, {.channels = {1}}, on_commit_clock(server));
    LargeFrames large;
    size_t written = 0;
    size_t reused = 0;
    const auto write = [&] {
        written++;
        if (large.write(forwarder).channels == nullptr) return false;
        reused++;
        return true;
    };
    while (server->live_commits.load() < 2) {
        write();
        ASSERT_AWAITED_SAME(server->written.load(), written);
    }
    // The first commit comes after at most FAST_COMMIT_FRAMES, so this waits for both.
    ASSERT_AWAITED_AT_LEAST(
        server->committed.load(),
        FAST_COMMIT_FRAMES + SLOW_COMMIT_FRAMES / 2
    );
    const auto sent = server->committed.load();
    // The forwarder thread gives the frames back when it waits for the next one. The
    // writes above can already reuse some.
    ASSERT_AWAITED(write());
    while (reused < sent && write()) {}
    ASSERT_EQ(reused, sent);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should count the large live frames that wait for a commit across the
/// forwarders of a budget, so many forwarders stay within a share of it.
TEST(ForwarderTest, CommitsLargeFramesWithinAShareOfASharedBudget) {
    const auto budget = std::make_shared<Budget>(size_t{16} * 1024 * 1024);
    const auto first = std::make_shared<GatedFactory>();
    const auto second = std::make_shared<GatedFactory>();
    first->allow(4);
    second->allow(1000);
    const ForwarderConfig cfg{.budget = budget, .commit_interval = x::telem::HOUR};
    Forwarder a(first, {.channels = {1}}, cfg);
    Forwarder b(second, {.channels = {1}}, cfg);
    x::defer::defer release([&first] { first->allow(1000); });
    for (size_t i = 0; i < 4; i++) {
        auto fr = x::telem::Frame(
            1,
            x::telem::Series(std::vector<float>(40000, static_cast<float>(i)))
        );
        ASSERT_NIL(a.write(fr));
    }
    // A fifth write that waits for a credit shows that a decided not to commit after
    // its fourth frame, before b holds any of the budget.
    ASSERT_NIL(a.write(frame(4)));
    ASSERT_AWAITED_SAME(first->started.load(), 5);
    for (size_t i = 0; i < 4; i++) {
        auto fr = x::telem::Frame(
            1,
            x::telem::Series(std::vector<float>(40000, static_cast<float>(i)))
        );
        ASSERT_NIL(b.write(fr));
    }
    ASSERT_AWAITED_SAME(second->live_commits.load(), 1);
    // b frees its share only after its commit returns, so it closes before a goes on.
    ASSERT_NIL(b.close());
    first->allow(1);
    ASSERT_NIL(a.close());
    ASSERT_EQ(first->written.load(), 5);
    ASSERT_EQ(first->live_commits.load(), 0);
    ASSERT_EQ(budget->held_sent(), 0);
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
    ASSERT_AWAITED_SAME(budget->used(), held - FRAME_SIZE);
    server->allow(2);
    ASSERT_AWAITED_SAME(budget->used(), 0);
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
    ASSERT_AWAITED_SAME(server->writes->size(), 1);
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
    ASSERT_AWAITED_SAME(server->writes->size(), 3);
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
    ASSERT_AWAITED_SAME(forwarder.dropped().failed, 3);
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
    ASSERT_AWAITED_SAME(server->writes->size(), 3);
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
    EXPECT_EQ(
        server->last_config().authorities,
        std::vector<x::control::Authority>{100}
    );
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
    ASSERT_AWAITED_SAME(opens.load(), 2);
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
    ASSERT_AWAITED_SAME(opens.load(), 2);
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
    ASSERT_TRUE(
        awaited([&] { return server->writing.load(); }, "server->writing.load()")
    );
    server->end();
    server->release();
    ASSERT_AWAITED_AT_LEAST(server->opens.load(), 2);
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
    server->end_stream(x::errors::INTERNAL);
    ASSERT_AWAITED(forwarder.write(frame(1)).matches(x::errors::INTERNAL));
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::INTERNAL);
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
    ASSERT_AWAITED_SAME(warnings->size(), 1);
    EXPECT_EQ(warnings->at(0).first, "Falling behind the Core");
    server->allow(2);
    ASSERT_AWAITED_SAME(server->written.load(), 3);
    EXPECT_EQ(warnings->size(), 1);
    server->allow(1);
    ASSERT_AWAITED_SAME(warnings->size(), 2);
    EXPECT_EQ(warnings->at(1).first, "");
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->allow(1);
    ASSERT_AWAITED_SAME(warnings->size(), 3);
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
    ASSERT_AWAITED_SAME(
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
    // The frames queue before the writer opens, so no write waits for the Core.
    server->reachable = false;
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = 100 * x::telem::MILLISECOND,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR}}
    );
    constexpr size_t frames = 500;
    for (size_t i = 0; i < frames; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->reachable = true;
    forwarder.retry();
    // A close before the writer opens drops the queue and drains nothing.
    ASSERT_AWAITED(server->written > 0);
    ASSERT_NIL(forwarder.close());
    const auto dropped = forwarder.dropped();
    // The Core takes about 5 frames before the timeout. A count does not grow when the
    // scheduler stalls the forwarder, as a time does.
    ASSERT_GT(dropped.stopped, frames - 100);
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
    ASSERT_AWAITED_SAME(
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
    ASSERT_AWAITED_SAME(server->writes->size(), 1);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should make writes wait for a Core that takes frames more slowly than the
/// task writes them, so the queue holds only a few milliseconds of frames.
TEST(ForwarderTest, PacesWritesToACoreSlowerThanTheTask) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(1));
    // The Core moves the clock, so a slow scheduler does not look like a stall.
    const auto clock = std::make_shared<TestClock>();
    server->clock = clock;
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN, .warn = record(warnings), .clock = [clock] {
             return clock->now();
         }}
    );
    ASSERT_NIL(forwarder.opened());
    size_t frames = 0;
    size_t most_queued = 0;
    const Deadline deadline("300 written frames");
    while (server->written < 300) {
        ASSERT_TRUE(deadline.check());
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
    ASSERT_AWAITED_SAME(warnings->at(warnings->size() - 1).first, "");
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
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    for (size_t i = 1; i < 10; i++) {
        auto paced = std::async(std::launch::async, [&] {
            return forwarder.write(frame(static_cast<float>(i)));
        });
        ASSERT_EQ(paced.wait_for(BLOCKED), std::future_status::timeout);
        server->allow(1);
        ASSERT_EQ(paced.wait_for(std::chrono::seconds(5)), std::future_status::ready);
        ASSERT_NIL(paced.get());
        ASSERT_AWAITED_SAME(server->started.load(), i + 1);
    }
    server->allow(1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written, 10);
}

/// @brief it should not make a write wait for the frames that queued during an outage
/// to reach the Core once it returns.
TEST(ForwarderTest, DoesNotPaceWritesOnTheBacklogOfAnOutage) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    const auto clock = std::make_shared<TestClock>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .clock = [clock] { return clock->now(); }}
    );
    constexpr size_t backlog = 100;
    for (size_t i = 0; i < backlog; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    std::future<x::errors::Error> task;
    // Without this, a failed assertion leaves a thread at the gate.
    x::defer::defer release([&server] { server->allow_all(); });
    server->restore();
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    task = std::async(std::launch::async, [&forwarder] {
        for (size_t i = 0; i < 10; i++)
            if (auto err = forwarder.write(frame(static_cast<float>(backlog + i))))
                return err;
        return x::errors::NIL;
    });
    // The Core takes no frame and the clock stands still, so nothing ends the wait of
    // a write that waits.
    ASSERT_EQ(task.wait_for(AWAIT_LIMIT), std::future_status::ready);
    ASSERT_NIL(task.get());
    EXPECT_EQ(server->written.load(), 0);
    server->allow_all();
    ASSERT_NIL(forwarder.close());
}

/// @brief it should make writes wait again for a Core slower than the task once the
/// backlog of an outage and the frames that queued behind it reach the Core.
TEST(ForwarderTest, PacesWritesAgainOnceTheBacklogOfAnOutageDrains) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(1));
    // The Core moves the clock, so a slow scheduler does not look like a stall.
    const auto clock = std::make_shared<TestClock>();
    server->clock = clock;
    server->reachable = false;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(200 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .clock = [clock] { return clock->now(); }}
    );
    for (int i = 0; i < 50; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->reachable = true;
    ASSERT_AWAITED(server->written > 0);
    size_t frames = 50;
    size_t most_queued = 0;
    const Deadline deadline("600 written frames");
    while (server->written < 600) {
        ASSERT_TRUE(deadline.check());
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
    const auto server = std::make_shared<GatedFactory>();
    const auto clock = std::make_shared<TestClock>();
    std::atomic<size_t> clock_reads = 0;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .commit_interval = x::telem::HOUR,
         .stall_floor = 2 * x::telem::MILLISECOND,
         .clock = [clock, &clock_reads] {
             ++clock_reads;
             return clock->now();
         }}
    );
    // Without this, a failed assertion leaves the forwarder thread at the gate.
    x::defer::defer unblock([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.opened());
    // Frames that cost far less than the stall floor keep the bound at the floor.
    for (size_t i = 1; i <= 3; i++) {
        ASSERT_NIL(forwarder.write(frame(0)));
        ASSERT_AWAITED_SAME(server->started.load(), i);
        clock->advance(std::chrono::microseconds(100));
        server->allow(1);
    }
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 4);
    clock->advance(std::chrono::milliseconds(30));
    for (int i = 0; i < 100; i++)
        ASSERT_NIL(forwarder.write(frame(0)));

    // The Core takes the frame in flight and starts the next one, span later.
    size_t started = 4;
    const auto take_frame = [&](const std::chrono::nanoseconds span) {
        clock->advance(span);
        server->allow(1);
        started++;
        ASSERT_AWAITED_SAME(server->started.load(), started);
    };
    ASSERT_NO_FATAL_FAILURE(take_frame(std::chrono::milliseconds(0)));

    constexpr size_t writes = 3;
    std::atomic<size_t> returned = 0;
    auto task = std::async(std::launch::async, [&] {
        for (size_t i = 0; i < writes; i++) {
            if (auto err = forwarder.write(frame(0))) return err;
            ++returned;
        }
        return x::errors::NIL;
    });
    x::defer::defer release([&server] { server->allow(1000); });
    // The gate holds the forwarder thread, so only a write that waits reads the clock,
    // each time it wakes.
    const auto write_waits = [&] {
        const size_t before = clock_reads;
        ASSERT_AWAITED_AT_LEAST(clock_reads.load(), before + 10);
    };
    for (size_t i = 0; i < writes; i++) {
        ASSERT_NO_FATAL_FAILURE(write_waits());
        ASSERT_NO_FATAL_FAILURE(take_frame(std::chrono::milliseconds(1)));
        ASSERT_NO_FATAL_FAILURE(write_waits());
        ASSERT_EQ(returned.load(), i);
        // The write reaches the stall bound with most of the queue still ahead of it.
        ASSERT_NO_FATAL_FAILURE(take_frame(std::chrono::milliseconds(1)));
        ASSERT_AWAITED_SAME(returned.load(), i + 1);
    }
    ASSERT_NIL(task.get());
    server->allow(1000);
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
    const Deadline fast("200 written frames");
    while (server->written < 200) {
        ASSERT_TRUE(fast.check());
        ASSERT_NIL(forwarder.write(frame(0)));
        frames++;
    }
    server->delay = std::chrono::milliseconds(3);
    const size_t slow_from = server->written;
    size_t most_queued = 0;
    const Deadline slow("200 more written frames");
    while (server->written < slow_from + 200) {
        ASSERT_TRUE(slow.check());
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
    const auto server = std::make_shared<GatedFactory>();
    const auto clock = std::make_shared<TestClock>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN, .clock = [clock] { return clock->now(); }}
    );
    std::future<x::errors::Error> task;
    // Without this, a failed assertion leaves a thread at the gate.
    x::defer::defer release([&server] { server->allow_all(); });
    ASSERT_NIL(forwarder.opened());
    size_t frames = 0;
    // The Core starts the next frame, once it takes the one before.
    const auto start_frame = [&] {
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(frames))));
        frames++;
        ASSERT_AWAITED_SAME(server->started.load(), frames);
    };
    const auto take_frame = [&](const std::chrono::nanoseconds cost) {
        clock->advance(cost);
        server->allow(1);
    };
    ASSERT_NO_FATAL_FAILURE(start_frame());
    take_frame(std::chrono::milliseconds(100));
    for (int i = 0; i < 3; i++) {
        ASSERT_NO_FATAL_FAILURE(start_frame());
        take_frame(std::chrono::microseconds(100));
    }
    ASSERT_NO_FATAL_FAILURE(start_frame());
    const size_t before = server->written;
    task = std::async(std::launch::async, [&forwarder, frames] {
        for (size_t i = 0; i < 5; i++)
            if (auto err = forwarder.write(frame(static_cast<float>(frames + i))))
                return err;
        return x::errors::NIL;
    });
    ASSERT_EQ(task.wait_for(BLOCKED), std::future_status::timeout);
    clock->advance(std::chrono::milliseconds(60));
    // A stall bound learned from the first frame would hold each write until the Core
    // took the frame ahead of it.
    ASSERT_EQ(task.wait_for(AWAIT_LIMIT), std::future_status::ready);
    ASSERT_NIL(task.get());
    EXPECT_EQ(server->written.load(), before);
    server->allow_all();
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
    const auto server = std::make_shared<GatedFactory>();
    const auto clock = std::make_shared<TestClock>();
    const auto reads = std::make_shared<std::atomic<size_t>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN, .clock = [clock, reads] {
             ++*reads;
             return clock->now();
         }}
    );
    x::defer::defer release([&server] { server->allow_all(); });
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    // The Core holds this frame, so only the writes below read the clock.
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    clock->advance(std::chrono::hours(1));
    const size_t before = *reads;
    constexpr size_t writes = 2000;
    for (size_t i = 1; i <= writes; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    // Each write reads the clock once to see the stall. A wait would read it again.
    EXPECT_EQ(*reads - before, writes);
}

/// @brief it should stop making writes wait once a slow Core stops taking frames, so
/// the queue absorbs the writes of the task.
TEST(ForwarderTest, StopsPacingWritesOnceTheCoreStalls) {
    const auto server = std::make_shared<SlowThenStuckFactory>(300);
    Forwarder forwarder(server, {.channels = {1}}, {.drain_timeout = SHORT_DRAIN});
    x::defer::defer release([&server] { server->lose(); });
    ASSERT_NIL(forwarder.opened());
    auto task = std::async(std::launch::async, [&] {
        const Deadline deadline("the Core to stall");
        while (!server->stuck) {
            if (const auto res = deadline.check(); !res)
                return x::errors::Error(x::errors::UNKNOWN, res.message());
            if (auto err = forwarder.write(frame(0))) return err;
        }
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
    ASSERT_NIL(forwarder.opened());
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
    ASSERT_AWAITED_SAME(server->opens(), 2);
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
    ASSERT_AWAITED_SAME(server->opens.load(), 1);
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
    ASSERT_AWAITED_SAME(server->writer_opens.load(), 1);
    forwarder.retry();
    ASSERT_AWAITED_SAME(server->writes->size(), 1);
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
    ASSERT_AWAITED_SAME(server->writes->size(), 2);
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
    ASSERT_AWAITED_SAME(server->writes->size(), 1);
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
    ASSERT_AWAITED_SAME(opens.load(), 1);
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

/// @brief a disk whose syncs return at once, for specs whose one-frame segments
/// would wait on many syncs of the real disk.
const x::fs::Disk FREE_DISK{
    .sync = [](const x::fs::File &) { return x::errors::NIL; },
    .sync_dir = [](const std::filesystem::path &) { return x::errors::NIL; },
};

class ForwarderSpoolTest : public ::testing::Test {
protected:
    std::filesystem::path dir;
    std::shared_ptr<spool::Spool> spool;
    /// @brief a budget that each queued frame holds until the spool has it.
    const std::shared_ptr<Budget> budget = std::make_shared<Budget>(1 << 20);

    void SetUp() override {
        this->dir = std::filesystem::temp_directory_path() /
                    ("forwarder_test_" + x::uuid::create().to_string());
        this->spool = ASSERT_NIL_P(spool::Spool::open({.dir = this->dir}));
    }

    /// @brief waits until done returns true. A stall fails after AWAIT_LIMIT with a
    /// message that names what the spec waited for and the segments of the spool.
    [[nodiscard]] ::testing::AssertionResult
    awaited(const std::function<bool()> &done, const std::string_view what) const {
        return x::testutil::eventually(
            done,
            [this, what] {
                std::stringstream ss;
                ss << timed_out(what) << "; segments:";
                for (const auto key: this->spool->segments())
                    ss << " " << key;
                return ss.str();
            },
            AWAIT_LIMIT,
            std::chrono::milliseconds(1)
        );
    }

    void TearDown() override {
        this->spool = nullptr;
        std::filesystem::remove_all(this->dir);
    }

    [[nodiscard]] static SegmentHeader segment_header() {
        return [] {
            return std::pair<spool::Header, x::errors::Error>{
                {
                    .cluster = x::uuid::create(),
                    .channels = {1},
                    .data_types = {x::telem::FLOAT32_T},
                },
                x::errors::NIL,
            };
        };
    }

    /// @brief opens the spool again in dir with the rest of cfg.
    void reopen(spool::Config cfg) {
        this->spool = nullptr;
        cfg.dir = this->dir;
        this->spool = ASSERT_NIL_P(spool::Spool::open(std::move(cfg)));
    }

    /// @returns the header of the segments of one task, as a restart finds them.
    [[nodiscard]] static spool::Header task_header() {
        return {
            .cluster = x::uuid::create(),
            .channels = {1},
            .data_types = {x::telem::FLOAT32_T},
            .task = x::uuid::create(),
        };
    }

    /// @returns the header of a segment of timed frames.
    [[nodiscard]] static spool::Header timed_header() {
        auto header = task_header();
        header.time_groups = {{1}};
        return header;
    }

    /// @returns a segment header that always gives header.
    [[nodiscard]] static SegmentHeader fixed_header(const spool::Header &header) {
        return [header] {
            return std::pair<spool::Header, x::errors::Error>{header, x::errors::NIL};
        };
    }

    /// @brief writes stamped(0) to stamped(count - 1) to one closed segment of spool.
    static void
    write_segment(spool::Spool &spool, const spool::Header &header, const int count) {
        const auto writer = ASSERT_NIL_P(spool.open_writer(header));
        for (int i = 0; i < count; i++)
            ASSERT_NIL(writer->write(stamped(static_cast<float>(i))));
        ASSERT_NIL(writer->close());
    }

    /// @returns a config whose budget holds four frames, so later frames spill to the
    /// spool.
    [[nodiscard]] ForwarderConfig spilling(Warn warn = {}) const {
        return {
            .budget = std::make_shared<Budget>(4 * FRAME_SIZE),
            .warn = std::move(warn),
            .spool = this->spool,
            .segment_header = segment_header(),
        };
    }

    /// @returns a config that spills past two frames, sets opened at the open, and
    /// starts no spill segment until disk_ready is set.
    [[nodiscard]] ForwarderConfig slow_disk(
        const std::shared_ptr<std::atomic<bool>> &opened,
        std::shared_future<void> disk_ready
    ) const {
        return {
            .budget = std::make_shared<Budget>(4 * FRAME_SIZE),
            .on_open = [opened] { *opened = true; },
            .spool = this->spool,
            .segment_header =
                [disk_ready = std::move(disk_ready),
                 calls = std::make_shared<std::atomic<int>>(0)] {
                    // The first call is the claim at the open, before any spill.
                    if ((*calls)++ > 0) disk_ready.wait();
                    return segment_header()();
                },
            .spill_size = 2 * FRAME_SIZE,
        };
    }

    /// @brief writes make(0), waits for the Core writer to start, and then writes
    /// make(1) to make(count - 1), so the frames past the budget spill.
    static void spill(
        Forwarder &forwarder,
        const GatedFactory &server,
        const int count,
        x::telem::Frame (*make)(float) = frame
    ) {
        ASSERT_NIL(forwarder.write(make(0)));
        ASSERT_TRUE(
            pipeline::awaited(
                [&] { return same(server.started.load(), 1); },
                "server.started.load() == 1"
            )
        );
        for (int i = 1; i < count; i++)
            ASSERT_NIL(forwarder.write(make(static_cast<float>(i))));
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

    /// @returns the channels that the filter dropped from each frame in the closed
    /// segments, oldest first.
    [[nodiscard]] std::vector<std::vector<std::uint32_t>> dropped() const {
        std::vector<std::vector<std::uint32_t>> dropped;
        for (const auto key: this->spool->segments()) {
            const auto [reader, err] = this->spool->open_reader(key);
            EXPECT_NIL(err);
            if (err) return dropped;
            while (true) {
                auto [fr, read_err] = reader->read();
                EXPECT_NIL(read_err);
                if (read_err || !fr.has_value()) break;
                dropped.push_back(reader->dropped());
            }
        }
        return dropped;
    }

    /// @returns a segment header for the float channels 1 and 2.
    [[nodiscard]] static SegmentHeader pair_header() {
        return fixed_header({
            .cluster = x::uuid::create(),
            .channels = {1, 2},
            .data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T},
        });
    }

    /// @returns a filter that drops channel 2.
    [[nodiscard]] static Filter drop_second() {
        return [](const x::telem::Frame &fr) {
            x::telem::Frame out;
            for (auto [key, series]: fr)
                if (key != 2) out.emplace(key, series.shallow_copy());
            return out;
        };
    }

    /// @returns a frame with value on channels 1 and 2.
    [[nodiscard]] static x::telem::Frame pair_frame(const float value) {
        x::telem::Frame fr(2);
        fr.emplace(1, x::telem::Series(value));
        fr.emplace(2, x::telem::Series(value));
        return fr;
    }

    /// @returns a segment header for the float channels 1, 2, and 3.
    [[nodiscard]] static SegmentHeader trio_header() {
        return fixed_header({
            .cluster = x::uuid::create(),
            .channels = {1, 2, 3},
            .data_types =
                {x::telem::FLOAT32_T, x::telem::FLOAT32_T, x::telem::FLOAT32_T},
        });
    }

    /// @returns a frame with samples of value on channels 1, 2, and 3, at stamp(value).
    [[nodiscard]] static x::telem::Frame
    trio_frame(const float value, const size_t samples = 1) {
        x::telem::Frame fr(3);
        for (const synnax::channel::Key key: {1, 2, 3}) {
            auto series = x::telem::Series(std::vector<float>(samples, value));
            series.time_range = {stamp(value), stamp(value) + x::telem::TimeSpan(1)};
            fr.emplace(key, std::move(series));
        }
        return fr;
    }

    /// @returns a filter that drops channel 2 while dropping is true.
    [[nodiscard]] static Filter
    drop_second_while(const std::shared_ptr<std::atomic<bool>> &dropping) {
        return [dropping](const x::telem::Frame &fr) {
            x::telem::Frame out;
            for (auto [key, series]: fr)
                if (key != 2 || !dropping->load())
                    out.emplace(key, series.shallow_copy());
            return out;
        };
    }

    /// @returns the result of a segment header that the spool refuses as full.
    [[nodiscard]] static std::pair<spool::Header, x::errors::Error> refusal() {
        return {{}, spool::FULL};
    }

    /// @returns a segment header that the spool always refuses as full.
    [[nodiscard]] static SegmentHeader refused_header() {
        return [] { return refusal(); };
    }

    /// @returns a segment header that gives header for the claim at the open, the
    /// first call, and refuses each later call. calls counts the calls.
    [[nodiscard]] static SegmentHeader refused_after_claim(
        const std::shared_ptr<std::atomic<int>> &calls,
        SegmentHeader header
    ) {
        return [calls, header = std::move(header)] {
            if ((*calls)++ == 0) return header();
            return refusal();
        };
    }

    /// @returns a segment header that refuses only the first spill, the call after
    /// the claim at the open. calls counts the calls.
    [[nodiscard]] static SegmentHeader
    refused_first_spill(const std::shared_ptr<std::atomic<int>> &calls) {
        return [calls, header = segment_header()] {
            if ((*calls)++ == 1) return refusal();
            return header();
        };
    }

    static constexpr size_t SPILL_FRAMES = 20;

    /// @returns a forwarder of time_groups that sends SPILL_FRAMES frames to server,
    /// which takes the first writes of them. The frames lack channel 2 when dropping.
    /// Most of them wait in a spill that the spool refuses once all are there. The
    /// spool takes later segments. The frame at long_frame has 11 samples.
    [[nodiscard]] std::unique_ptr<Forwarder> unstored_spill(
        const std::shared_ptr<GatedFactory> &server,
        std::vector<std::vector<synnax::channel::Key>> time_groups,
        const bool dropping = true,
        const size_t writes = 100000,
        const std::optional<size_t> long_frame = std::nullopt
    ) const {
        // The forwarder filters frame 0 only when no writer is open at its write.
        server->hold_opens = true;
        std::promise<void> filled;
        auto calls = std::make_shared<std::atomic<int>>(0);
        auto forwarder = std::make_unique<Forwarder>(
            server,
            synnax::framer::WriterConfig{
                .channels = {1, 2, 3},
                .time_groups = std::move(time_groups),
            },
            ForwarderConfig{
                .budget = std::make_shared<Budget>(4 * FRAME_SIZE),
                .drain_timeout = SHORT_DRAIN,
                .breaker = {.base_interval = x::telem::MILLISECOND},
                .spool = this->spool,
                .segment_header =
                    [calls,
                     header = trio_header(),
                     full = filled.get_future().share()] {
                        // The first call is the claim at the open.
                        if ((*calls)++ != 1) return header();
                        full.wait();
                        return refusal();
                    },
                .filter = drop_second_while(
                    std::make_shared<std::atomic<bool>>(dropping)
                ),
            }
        );
        EXPECT_NIL(forwarder->write(trio_frame(0)));
        server->release_opens();
        server->await_started(1);
        for (size_t i = 1; i < SPILL_FRAMES; i++)
            EXPECT_NIL(forwarder->write(
                trio_frame(static_cast<float>(i), i == long_frame ? 11 : 1)
            ));
        filled.set_value();
        server->allow(writes);
        return forwarder;
    }

    /// @returns a forwarder with budget that sends count frames of make to server,
    /// which takes the first writes of them. The frames past the budget wait in a spill
    /// that the spool refuses once all are there. It takes later segments unless full.
    [[nodiscard]] std::unique_ptr<Forwarder> unstored_frames(
        const std::shared_ptr<GatedFactory> &server,
        const std::shared_ptr<Budget> &budget,
        const size_t count,
        const std::function<x::telem::Frame(float)> &make,
        const size_t writes,
        const bool full
    ) const {
        std::promise<void> filled;
        auto calls = std::make_shared<std::atomic<int>>(0);
        auto forwarder = std::make_unique<Forwarder>(
            server,
            synnax::framer::WriterConfig{.channels = {1}},
            ForwarderConfig{
                .budget = budget,
                .drain_timeout = SHORT_DRAIN,
                .commit_interval = x::telem::HOUR,
                .breaker = {.base_interval = x::telem::MILLISECOND},
                .spool = this->spool,
                .segment_header = [calls,
                                   full,
                                   header = segment_header(),
                                   ready = filled.get_future().share()] {
                    // The first call is the claim at the open.
                    const auto call = (*calls)++;
                    if (call == 0 || (call > 1 && !full)) return header();
                    ready.wait();
                    return refusal();
                },
            }
        );
        EXPECT_NIL(forwarder->write(make(0)));
        server->await_started(1);
        for (size_t i = 1; i < count; i++)
            EXPECT_NIL(forwarder->write(make(static_cast<float>(i))));
        filled.set_value();
        server->allow(writes);
        return forwarder;
    }

    /// @returns the values from 0 to before n.
    [[nodiscard]] static std::vector<float> first_values(const size_t n) {
        std::vector<float> values;
        values.reserve(n);
        for (size_t i = 0; i < n; i++)
            values.push_back(static_cast<float>(i));
        return values;
    }

    /// @brief opens the spool again with the rest of cfg. Once the test sets the
    /// returned count to 0, the spool counts its syncs from 0 and fails the sync at
    /// failing.
    std::shared_ptr<std::atomic<int>>
    reopen_failing_sync(const int failing, spool::Config cfg = {}) {
        auto syncs = std::make_shared<std::atomic<int>>(-1);
        cfg.on_sync = [syncs, failing](const x::errors::Error &err) {
            if (syncs->load() >= 0 && (*syncs)++ == failing)
                return x::errors::Error("test.disk", "disk failed");
            return err;
        };
        this->reopen(std::move(cfg));
        return syncs;
    }
};

/// @brief it should store its queue in the spool when it stops during a backoff.
TEST_F(ForwarderSpoolTest, SpoolsItsQueueWhenItStopsDuringABackoff) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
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
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = [] {
             return std::pair<spool::Header, x::errors::Error>{
                 {},
                 x::errors::Error(SPOOL_UNREADY, "no channels yet")
             };
         }}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->writes->size(), 3);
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
         .spool = failing,
         .segment_header = segment_header()}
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
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    // The spool cannot start a segment, so the first frame stays in the queue.
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_AT_LEAST(this->spool->refused(), 1);
    *syncs = 0;
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_AT_LEAST(syncs->load(), 4);
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                const auto shown = warnings->snapshot();
                return !shown.empty() &&
                       shown.back().first == "Failed to store spooled frames";
            }();
        },
        "[&] { const auto shown = warnings->snapshot(); return !shown.empty() && shown.back().first == \"Failed to store spooled frames\"; }()"
    ));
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
         .spool = failing,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                const auto shown = warnings->snapshot();
                return std::ranges::any_of(shown, [](const auto &w) {
                    return w.first == "Failed to store spooled frames";
                });
            }();
        },
        "[&] { const auto shown = warnings->snapshot(); return std::ranges::any_of(shown, [](const auto &w) { return w.first == \"Failed to store spooled frames\"; }); }()"
    ));
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                const auto shown = warnings->snapshot();
                return !shown.empty() &&
                       shown.back().first != "Failed to store spooled frames";
            }();
        },
        "[&] { const auto shown = warnings->snapshot(); return !shown.empty() && shown.back().first != \"Failed to store spooled frames\"; }()"
    ));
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
    auto closes = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.warn = record(warnings),
         .on_close = [closes] { ++*closes; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = failing,
         .segment_header = segment_header(),
         .filter =
             [stored](const x::telem::Frame &fr) {
                 (*stored)++;
                 return fr.shallow_copy();
             }}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(stored->load(), 1);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->writer_opens.load(), 2);
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                const auto shown = warnings->snapshot();
                return !shown.empty() &&
                       shown.back().first == "Failed to store spooled frames";
            }();
        },
        "[&] { const auto shown = warnings->snapshot(); return !shown.empty() && shown.back().first == \"Failed to store spooled frames\"; }()"
    ));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_AWAITED_SAME(server->ops->size(), 2);
    ASSERT_NIL(forwarder.write(frame(3)));
    // A retry before the failed writer closes does nothing.
    ASSERT_AWAITED_SAME(closes->load(), 2);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->writer_opens.load(), 3);
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                const auto shown = warnings->snapshot();
                return !shown.empty() && shown.back().first.empty();
            }();
        },
        "[&] { const auto shown = warnings->snapshot(); return !shown.empty() && shown.back().first.empty(); }()"
    ));
    ASSERT_NIL(forwarder.close());
}

/// @brief it should store its queue in the spool when it stops while a Core open
/// blocks past the drain timeout.
TEST_F(ForwarderSpoolTest, SpoolsItsQueueWhenItCancelsAStuckOpen) {
    const auto server = std::make_shared<StuckOpenFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->cancelled.load(), 1);
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief the call of a writer that a Core never answers.
enum class Unanswered : std::uint8_t { WRITE, COMMIT, CLOSE };

/// @brief opens Core writers that take each frame, except that one call of the
/// synnax::framer::PersistOnly writer gets no answer until its canceler ends it.
class SilentBacklogFactory final : public ::driver::pipeline::WriterFactory {
    const Unanswered unanswered;
    std::promise<void> reached;
    std::promise<void> ended;
    std::shared_future<void> done = this->ended.get_future().share();
    std::once_flag once;

    class Writer final : public ::driver::pipeline::Writer {
        SilentBacklogFactory &factory;
        const bool silent;
        /// @brief outlives hold, as in the client.
        const std::shared_ptr<freighter::Canceler> canceler;
        std::optional<freighter::Canceler::Hold> hold;
        size_t writes = 0;
        size_t commits = 0;

        /// @brief waits for the canceler when call is the one with no answer.
        x::errors::Error answer(const Unanswered call, const bool now) {
            if (!this->silent || !now || call != this->factory.unanswered)
                return x::errors::NIL;
            this->factory.reached.set_value();
            this->factory.done.wait();
            return x::errors::CANCELLED;
        }

    public:
        Writer(
            SilentBacklogFactory &factory,
            const bool silent,
            std::shared_ptr<freighter::Canceler> canceler,
            std::optional<freighter::Canceler::Hold> hold
        ):
            factory(factory),
            silent(silent),
            canceler(std::move(canceler)),
            hold(std::move(hold)) {}

        x::errors::Error write(const x::telem::Frame &) override {
            return this->answer(Unanswered::WRITE, ++this->writes == 2);
        }

        x::errors::Error commit() override {
            return this->answer(Unanswered::COMMIT, ++this->commits == 2);
        }

        x::errors::Error close() override {
            return this->answer(Unanswered::CLOSE, true);
        }
    };

public:
    /// @brief ready once the call with no answer begins.
    std::future<void> waiting = this->reached.get_future();

    explicit SilentBacklogFactory(const Unanswered unanswered):
        unanswered(unanswered) {}

    /// @brief ends the call that waits.
    void end() {
        std::call_once(this->once, [this] { this->ended.set_value(); });
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        const bool silent = config.mode == synnax::framer::PersistOnly;
        std::optional<freighter::Canceler::Hold> hold;
        if (silent) {
            hold = canceler->hold([this] { this->end(); });
            if (!hold) return {nullptr, x::errors::CANCELLED};
        }
        return {
            std::make_unique<Writer>(*this, silent, canceler, std::move(hold)),
            x::errors::NIL,
        };
    }
};

class ForwarderSilentBacklogTest : public ForwarderSpoolTest,
                                   public ::testing::WithParamInterface<Unanswered> {};

/// @brief it should stop at the drain deadline while the backlog writer waits on a Core
/// that never answers, and keep the frames that no commit confirmed in the spool.
TEST_P(ForwarderSilentBacklogTest, StopsAtTheDrainDeadline) {
    const auto header = task_header();
    write_segment(*this->spool, header, 3);
    const auto server = std::make_shared<SilentBacklogFactory>(GetParam());
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .commit_frames = 1,
         .spool = this->spool,
         .segment_header = fixed_header(header)}
    );
    std::future<x::errors::Error> closed;
    // Ends the call after a failure, so the forwarder can stop.
    x::defer::defer end([&server] { server->end(); });
    ASSERT_EQ(server->waiting.wait_for(AWAIT_LIMIT), std::future_status::ready);
    closed = std::async(std::launch::async, [&] { return forwarder.close(); });
    ASSERT_EQ(closed.wait_for(std::chrono::seconds(5)), std::future_status::ready)
        << "the stop waits on the backlog writer";
    ASSERT_NIL(closed.get());
    ASSERT_EQ(
        this->spooled(),
        GetParam() == Unanswered::CLOSE ? std::vector<float>{}
                                        : (std::vector<float>{1, 2})
    );
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

INSTANTIATE_TEST_SUITE_P(
    Calls,
    ForwarderSilentBacklogTest,
    ::testing::Values(Unanswered::WRITE, Unanswered::COMMIT, Unanswered::CLOSE),
    [](const ::testing::TestParamInfo<Unanswered> &info) {
        if (info.param == Unanswered::WRITE) return "Write";
        return info.param == Unanswered::COMMIT ? "Commit" : "Close";
    }
);

/// @brief it should cancel a live writer that opened before the drain deadline, when
/// the deadline passes while the forwarder claims the segments of its task.
TEST_F(ForwarderSpoolTest, CancelsAWriterThatOpenedDuringAClaim) {
    const auto server = std::make_shared<GatedFactory>();
    std::promise<void> claiming;
    std::promise<void> claim;
    std::atomic<size_t> headers = 0;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = x::telem::TimeSpan(0),
         .spool = this->spool,
         .segment_header = [&]() -> std::pair<spool::Header, x::errors::Error> {
             // The first claim is before the open, so the second one is after it.
             if (++headers == 1) return {{}, SPOOL_UNREADY};
             if (headers == 2) {
                 claiming.set_value();
                 claim.get_future().wait();
             }
             return segment_header()();
         }}
    );
    std::future<x::errors::Error> closed;
    x::defer::defer end([&claim] { claim.set_value(); });
    ASSERT_EQ(claiming.get_future().wait_for(AWAIT_LIMIT), std::future_status::ready);
    closed = std::async(std::launch::async, [&] { return forwarder.close(); });
    ASSERT_AWAITED(server->cancelled());
}

/// @brief it should spool each write of a backoff at once.
TEST_F(ForwarderSpoolTest, SpoolsEachWriteOfABackoffAtOnce) {
    const auto server = factory({freighter::UNREACHABLE});
    // A write reserves its bytes in the budget, and the store releases them.
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget,
         .drop_report_interval = x::telem::HOUR,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(budget->used(), 0);
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_AWAITED_SAME(budget->used(), 0);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1}));
}

/// @brief it should spool the frames of an outage, and send them through a persist only
/// writer beside the live writer, which sends newer frames.
TEST_F(ForwarderSpoolTest, SendsAnOutageThroughAPersistOnlyWriter) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_AWAITED_SAME(server->writer_opens.load(), 1);
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    // A retry spools the queue before it opens the next writer.
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->writer_opens.load(), 2);
    for (int i = 3; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(server->writes->size(), 2);
    ASSERT_AWAITED_SAME(server->persisted->size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), std::vector<float>{});
    for (int i = 0; i < 3; i++)
        ASSERT_EQ(server->persisted->at(i).at<float>(1, 0), static_cast<float>(i));
    for (int i = 0; i < 2; i++)
        ASSERT_EQ(server->writes->at(i).at<float>(1, 0), static_cast<float>(i + 3));
    ASSERT_EQ(server->persist_only_configs.size(), 1);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should send live frames to the Core while it sends a long outage through
/// the persist only writer, so new data does not wait behind the outage.
TEST_F(ForwarderSpoolTest, SendsLiveFramesWhileALongOutageReplays) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    auto stored = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.backlog_slice = x::telem::MILLISECOND,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header(),
         .filter = [stored](const x::telem::Frame &fr) {
             (*stored)++;
             return fr.shallow_copy();
         }}
    );
    x::defer::defer release([&server] { server->allow(100000); });
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    constexpr int outage = 500;
    for (int i = 0; i < outage; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(stored->load(), outage);
    // The outage takes about 100 ms to store, and each slice about 1 ms.
    server->persist_delay = 200 * x::telem::MICROSECOND.nanoseconds();
    server->allow(100000);
    server->restore();
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->starts().size(), 1);
    ASSERT_NIL(forwarder.write(stamped(outage)));
    ASSERT_AWAITED_SAME(server->written.load(), static_cast<size_t>(outage + 1));
    ASSERT_NIL(forwarder.close());
    const auto values = server->written_values();
    const auto live = std::ranges::find(values, static_cast<float>(outage));
    const auto last = std::ranges::find(values, static_cast<float>(outage - 1));
    ASSERT_LT(live, last);
    ASSERT_EQ(server->persisted_values().size(), outage);
    ASSERT_EQ(server->starts().front(), x::telem::Timestamp(0));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief a Core on a slow link. Each open and commit moves the clock by a round trip
/// that is longer than a backlog slice, and each replayed frame moves it by a fifth of
/// a slice.
class SlowLinkCore final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::vector<size_t> commits;
    std::vector<size_t> live_commits;
    std::vector<float> values;
    std::latch opens{1};

    class Writer final : public ::driver::pipeline::Writer {
        SlowLinkCore &core;
        const bool backlog;
        size_t frames = 0;

    public:
        Writer(SlowLinkCore &core, const bool backlog): core(core), backlog(backlog) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            this->frames++;
            if (this->backlog)
                this->core.clock->advance(SLICE.chrono() / FRAMES_PER_SLICE);
            std::lock_guard lock(this->core.mu);
            this->core.values.push_back(fr.at<float>(1, 0));
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error commit() override {
            this->core.clock->advance(ROUND_TRIP.chrono());
            if (!this->backlog && this->core.on_live_commit)
                this->core.on_live_commit();
            std::lock_guard lock(this->core.mu);
            auto &sizes = this->backlog ? this->core.commits : this->core.live_commits;
            sizes.push_back(std::exchange(this->frames, 0));
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    static constexpr auto SLICE = 50 * x::telem::MILLISECOND;
    static constexpr auto ROUND_TRIP = 2 * SLICE;
    static constexpr int FRAMES_PER_SLICE = 5;

    const std::shared_ptr<TestClock> clock = std::make_shared<TestClock>();

    /// @brief called while the live writer waits for a commit. Set it before start().
    std::function<void()> on_live_commit;

    /// @brief lets the writers open.
    void start() { this->opens.count_down(); }

    /// @returns the frames in each commit of the backlog writer, in order.
    std::vector<size_t> committed() {
        std::lock_guard lock(this->mu);
        return this->commits;
    }

    /// @returns the frames in each commit of the live writer, in order.
    std::vector<size_t> live_committed() {
        std::lock_guard lock(this->mu);
        return this->live_commits;
    }

    /// @returns the values that both writers wrote, in order.
    std::vector<float> written() {
        std::lock_guard lock(this->mu);
        return this->values;
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        this->opens.wait();
        this->clock->advance(ROUND_TRIP.chrono());
        return {
            std::make_unique<Writer>(*this, config.mode == synnax::framer::PersistOnly),
            x::errors::NIL
        };
    }

    /// @returns the config of a forwarder of the frames of header that uses clock.
    [[nodiscard]] ForwarderConfig
    config(const std::shared_ptr<spool::Spool> &spool, SegmentHeader header) const {
        return {
            .backlog_slice = SLICE,
            .spool = spool,
            .segment_header = std::move(header),
            .clock = [clock = this->clock] { return clock->now(); },
        };
    }
};

/// @brief it should fill each slice of a replay with frames when the round trip to the
/// Core is longer than the slice, with one commit for each slice and none at the end of
/// the segment, which has no more frames to confirm.
TEST_F(ForwarderSpoolTest, FillsEachSliceOfAReplayOnASlowLink) {
    const auto header = task_header();
    write_segment(*this->spool, header, 4 * SlowLinkCore::FRAMES_PER_SLICE);
    const auto core = std::make_shared<SlowLinkCore>();
    Forwarder forwarder(
        core,
        {.channels = {1}},
        core->config(this->spool, fixed_header(header))
    );
    core->start();
    ASSERT_TRUE(this->awaited(
        [&] { return this->spool->segments().empty(); },
        "this->spool->segments().empty()"
    ));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(core->committed(), (std::vector<size_t>{5, 5, 5, 5}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should end a slice at the commit of the last frames of a segment when that
/// commit passes the end of the slice, so live frames wait for one commit.
TEST_F(ForwarderSpoolTest, EndsASliceAtTheEndOfASegmentOnASlowLink) {
    const auto header = task_header();
    for (int segment = 0; segment < 2; segment++) {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (int i = 0; i < 3; i++)
            ASSERT_NIL(writer->write(stamped(static_cast<float>(3 * segment + i))));
        ASSERT_NIL(writer->close());
    }
    const auto core = std::make_shared<SlowLinkCore>();
    Forwarder forwarder(
        core,
        {.channels = {1}},
        core->config(this->spool, fixed_header(header))
    );
    core->start();
    ASSERT_TRUE(this->awaited(
        [&] { return this->spool->segments().empty(); },
        "this->spool->segments().empty()"
    ));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(core->committed(), (std::vector<size_t>{3, 3}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should send the live frames that queue during a commit of the live writer
/// before the next slice of a replay, so they wait for one round trip, and send one
/// slice after them though they commit too.
TEST_F(ForwarderSpoolTest, SendsTheFramesOfALiveCommitBeforeTheNextSlice) {
    const auto header = task_header();
    write_segment(*this->spool, header, 4);
    const auto core = std::make_shared<SlowLinkCore>();
    auto cfg = core->config(this->spool, fixed_header(header));
    cfg.commit_frames = 1;
    Forwarder forwarder(core, {.channels = {1}}, cfg);
    float live = 10;
    core->on_live_commit = [&] {
        if (live < 16) EXPECT_NIL(forwarder.write(stamped(live++)));
    };
    ASSERT_NIL(forwarder.write(stamped(live++)));
    core->start();
    ASSERT_AWAITED_SAME(core->written().size(), 10);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(
        core->written(),
        (std::vector<float>{0, 10, 11, 1, 12, 13, 2, 14, 15, 3})
    );
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should commit once the commit interval passes only after it sends the
/// frames that it took from the queue, so none of them waits for the commit.
TEST_F(ForwarderSpoolTest, CommitsAfterTheFramesItTookFromTheQueue) {
    const auto core = std::make_shared<SlowLinkCore>();
    auto cfg = core->config(this->spool, segment_header());
    cfg.commit_interval = x::telem::TimeSpan(0);
    Forwarder forwarder(core, {.channels = {1}}, cfg);
    float live = 0;
    core->on_live_commit = [&] {
        while (live < 4)
            EXPECT_NIL(forwarder.write(stamped(live++)));
    };
    ASSERT_NIL(forwarder.write(stamped(live++)));
    core->start();
    ASSERT_AWAITED_SAME(core->written().size(), 4);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(core->live_committed(), (std::vector<size_t>{1, 3}));
    ASSERT_EQ(core->written(), (std::vector<float>{0, 1, 2, 3}));
}

/// @brief it should send a live frame that the task read before the live writer
/// opened, after the outage, through the live writer, which opens with no start and so
/// claims from its first frame.
TEST_F(ForwarderSpoolTest, SendsALiveFrameFromBeforeItsOpenThroughTheLiveWriter) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_TRUE(this->awaited(
        [&] { return std::filesystem::exists(this->dir / "0.seg"); },
        "segment 0.seg"
    ));
    server->restore();
    server->allow(1000);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->starts().size(), 1);
    ASSERT_NIL(forwarder.write(stamped(3)));
    ASSERT_AWAITED_SAME(server->written.load(), 4);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(server->starts(), std::vector{x::telem::Timestamp(0)});
}

/// @brief it should send the frames that it kept in its queue while the Core refused
/// its subject through the live writer, which opens with no start.
TEST_F(ForwarderSpoolTest, SendsTheFramesItKeptWhileItsSubjectWasTaken) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose(x::errors::SUBJECT_TAKEN);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    server->restore();
    server->allow(1000);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->written.load(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_TRUE(server->persisted_values().empty());
    ASSERT_EQ(server->starts(), std::vector{x::telem::Timestamp(0)});
    ASSERT_EQ(this->spooled(), std::vector<float>{});
}

/// @brief it should wait while another writer holds the time range of an outage, show
/// that it waits, and send the outage once the other writer lets go.
TEST_F(ForwarderSpoolTest, WaitsForAnotherWriterThatHoldsTheRangeOfAnOutage) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = this->budget,
         .held_wait = x::telem::HOUR,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow_all(); });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(this->budget->used(), 0);
    server->held_range = true;
    server->allow_all();
    server->restore();
    ASSERT_AWAITED_AT_LEAST(server->held_commits.load(), 2);
    ASSERT_AWAITED(waits_for_writer(warnings));
    ASSERT_NIL(forwarder.write(stamped(3)));
    ASSERT_AWAITED_SAME(server->written.load(), 1);
    server->held_range = false;
    ASSERT_AWAITED_SAME(server->persisted_values().size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep an outage while the disk of the Core is full, send live frames
/// on the same writer in the meantime, and store the outage once the disk has room.
TEST_F(ForwarderSpoolTest, KeepsAnOutageWhileTheDiskOfTheCoreIsFull) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = this->budget,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(this->budget->used(), 0);
    server->disk_full = true;
    server->allow(100000);
    server->restore();
    ASSERT_AWAITED_AT_LEAST(server->disk_full_writes.load(), 2);
    ASSERT_NIL(forwarder.write(stamped(3)));
    ASSERT_AWAITED_SAME(server->streamed_count.load(), 1);
    const auto tries = server->disk_full_writes.load();
    ASSERT_AWAITED_AT_LEAST(server->disk_full_writes.load(), tries + 2);
    ASSERT_NIL(forwarder.write(stamped(4)));
    ASSERT_AWAITED_SAME(server->streamed_count.load(), 2);
    ASSERT_EQ(server->starts().size(), 1);
    server->disk_full = false;
    ASSERT_AWAITED_SAME(server->persisted_values().size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(server->streamed_values(), (std::vector<float>{3, 4}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should wait longer after each try to store an outage on a full disk.
TEST_F(ForwarderSpoolTest, WaitsLongerAfterEachTryOnAFullDisk) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = this->budget,
         .breaker =
             {.base_interval = x::telem::MILLISECOND,
              .scale = 1e9f,
              .max_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(stamped(0)));
    ASSERT_AWAITED_SAME(this->budget->used(), 0);
    server->disk_full = true;
    server->allow(100000);
    server->restore();
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_AT_LEAST(server->disk_full_writes.load(), 2);
    // The backlog writer gets turns between these live frames.
    for (size_t i = 1; i <= 5; i++) {
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
        ASSERT_AWAITED_SAME(server->streamed_count.load(), i);
    }
    ASSERT_EQ(server->disk_full_writes.load(), 2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_FALSE(this->spool->segments().empty());
}

/// @brief it should wait the base interval again on a full disk once the Core stored
/// an outage in between.
TEST_F(ForwarderSpoolTest, WaitsTheBaseIntervalAgainOnceTheDiskHadRoom) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = this->budget,
         .breaker =
             {.base_interval = x::telem::MILLISECOND,
              .scale = 1e9f,
              .max_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    server->allow(100000);
    for (size_t i = 0; i < 2; i++) {
        server->lose();
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
        ASSERT_AWAITED_SAME(this->budget->used(), 0);
        server->disk_full_left = 1;
        server->disk_full = true;
        server->restore();
        ASSERT_TRUE(forwarder.retry());
        ASSERT_AWAITED_SAME(server->persisted_values().size(), i + 1);
        ASSERT_EQ(server->disk_full_writes.load(), i + 1);
    }
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should wait the base interval again on a full disk when the link broke
/// after the Core stored an outage and before the commit confirmed it.
TEST_F(ForwarderSpoolTest, WaitsTheBaseIntervalAgainAfterALostCommitOnAFullDisk) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = this->budget,
         .breaker =
             {.base_interval = x::telem::MILLISECOND,
              .scale = 1e9f,
              .max_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    server->allow(100000);
    server->lose_after_next_persist = true;
    for (size_t i = 0; i < 2; i++) {
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
        ASSERT_AWAITED_SAME(this->budget->used(), 0);
        server->disk_full_left = 1;
        server->disk_full = true;
        server->restore();
        ASSERT_TRUE(forwarder.retry());
        ASSERT_AWAITED_SAME(server->persisted_values().size(), i + 1);
        ASSERT_EQ(server->disk_full_writes.load(), i + 1);
    }
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep the frames of a spill that the Core streams and does not
/// store, because its disk is full, and store them once the disk has room.
TEST_F(ForwarderSpoolTest, KeepsASpillThatTheCoreStreamsAndDoesNotStore) {
    const auto server = std::make_shared<GatedFactory>();
    server->disk_full = true;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    constexpr int frames = 20;
    ASSERT_NIL(forwarder.write(stamped(0)));
    server->await_started(1);
    for (int i = 1; i < frames; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    server->allow(100000);
    ASSERT_AWAITED_AT_LEAST(server->disk_full_writes.load(), 2);
    std::vector<float> all(frames);
    // NOLINTNEXTLINE(modernize-use-ranges): macOS libc++ has no std::ranges::iota.
    std::iota(all.begin(), all.end(), 0.0f);
    ASSERT_EQ(server->streamed_values(), all);
    ASSERT_NIL(forwarder.write(stamped(frames)));
    ASSERT_AWAITED_SAME(server->streamed_count.load(), frames + 1);
    server->disk_full = false;
    ASSERT_TRUE(awaited(
        [&] {
            const auto values = server->persisted_values();
            return !values.empty() && values.back() == frames - 1;
        },
        "the last frame of the spill"
    ));
    ASSERT_NIL(forwarder.close());
    const auto stored = server->persisted_values();
    ASSERT_GT(stored.size(), frames / 2);
    ASSERT_EQ(stored, std::vector<float>(all.end() - stored.size(), all.end()));
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should offer a frame that the spool refused to the spool again when the
/// disk of the Core is full, and store it once the disk has room.
TEST_F(ForwarderSpoolTest, KeepsARefusedSpillFrameWhileTheDiskOfTheCoreIsFull) {
    const auto server = std::make_shared<GatedFactory>();
    server->disk_full = true;
    auto calls = std::make_shared<std::atomic<int>>(0);
    std::atomic<bool> opened = false;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .on_open = [&opened] { opened = true; },
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = refused_first_spill(calls)}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED_SAME(opened.load(), true);
    // Frames 0 to 3 fill the queue, and the spool refuses frame 4.
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_AT_LEAST(calls->load(), 2);
    server->allow(100000);
    ASSERT_AWAITED_AT_LEAST(server->disk_full_writes.load(), 2);
    ASSERT_EQ(server->streamed_values(), (std::vector<float>{0, 1, 2, 3, 4}));
    server->disk_full = false;
    ASSERT_AWAITED_SAME(server->persisted_values().size(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), std::vector<float>{4});
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should count a frame that neither the spool nor the full disk of the Core
/// takes, and keep its live writer open.
TEST_F(ForwarderSpoolTest, CountsARefusedSpillFrameWhileTheDiskOfTheCoreIsFull) {
    const auto server = std::make_shared<GatedFactory>();
    server->disk_full = true;
    auto calls = std::make_shared<std::atomic<int>>(0);
    std::atomic<bool> opened = false;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .on_open = [&opened] { opened = true; },
         .spool = this->spool,
         .segment_header = refused_after_claim(calls, segment_header())}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED_SAME(opened.load(), true);
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_AT_LEAST(calls->load(), 2);
    server->allow(100000);
    ASSERT_AWAITED_SAME(forwarder.dropped().unspooled, 1);
    ASSERT_NIL(forwarder.write(stamped(5)));
    ASSERT_AWAITED_SAME(server->streamed_count.load(), 6);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->streamed_values(), (std::vector<float>{0, 1, 2, 3, 4, 5}));
    ASSERT_EQ(server->starts().size(), 1);
    ASSERT_EQ(forwarder.dropped().total(), 1);
}

/// @brief it should count a frame that lacks channels that the authority filter
/// dropped, when neither the spool nor the full disk of the Core takes it.
TEST_F(ForwarderSpoolTest, CountsARefusedSpillFrameWithDroppedChannelsOnAFullDisk) {
    constexpr size_t TRIO_SIZE = FRAME_SIZE + 2 * (SERIES_OVERHEAD + sizeof(float));
    const auto server = std::make_shared<GatedFactory>();
    server->disk_full = true;
    auto calls = std::make_shared<std::atomic<int>>(0);
    std::atomic<bool> opened = false;
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}},
        {.budget = std::make_shared<Budget>(4 * TRIO_SIZE),
         .on_open = [&opened] { opened = true; },
         .spool = this->spool,
         .segment_header = refused_after_claim(calls, trio_header()),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED_SAME(opened.load(), true);
    // Frames 0 to 3 fill the queue, and the spool refuses frame 4.
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    ASSERT_AWAITED_AT_LEAST(calls->load(), 2);
    server->allow(100000);
    ASSERT_AWAITED_SAME(forwarder.dropped().unspooled, 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_TRUE(server->persisted_values().empty());
    ASSERT_EQ(forwarder.dropped().total(), 1);
}

/// @brief it should drop only the frames of an outage that another writer holds once
/// the hold outlasts held_wait, and send the frames before and after them.
TEST_F(ForwarderSpoolTest, DropsOnlyTheHeldFramesOfAnOutage) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    const auto clock = std::make_shared<TestClock>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = this->budget,
         .drop_report_interval = x::telem::HOUR,
         .held_wait = x::telem::MINUTE,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header(),
         .clock = [clock] { return clock->now(); }}
    );
    x::defer::defer release([&server] { server->allow_all(); });
    for (int i = 0; i < 6; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(this->budget->used(), 0);
    server->held_values = {2, 3};
    server->allow_all();
    server->restore();
    ASSERT_AWAITED(waits_for_writer(warnings));
    // An advance during a batch ends its slice, so the frames before the held range can
    // commit and start the wait again. The clock thus moves until the outage ends. The
    // spec checks values, since a count includes held frames before their commit.
    const std::vector<float> sent{0, 1, 4, 5};
    ASSERT_TRUE(awaited(
        [&] {
            clock->advance(std::chrono::minutes(2));
            return server->persisted_values() == sent;
        },
        "server->persisted_values() == sent"
    ));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), sent);
    ASSERT_EQ(forwarder.dropped().uncontrolled, 2);
}

/// @brief it should send a spill of the live writer in batches while an expired hold
/// makes the backlog writer commit each frame alone.
TEST_F(ForwarderSpoolTest, SendsALiveSpillInBatchesDuringAnExpiredHold) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    const auto clock = std::make_shared<TestClock>();
    const auto warnings = std::make_shared<Warnings>();
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget,
         .drop_report_interval = x::telem::HOUR,
         .held_wait = x::telem::MINUTE,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header(),
         .clock = [clock] { return clock->now(); }}
    );
    x::defer::defer release([&server] { server->allow(100000); });
    constexpr int outage = 1000;
    for (int i = 0; i < outage; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(budget->used(), 0);
    server->held_opens = true;
    server->restore();
    static_cast<void>(forwarder.retry());
    ASSERT_AWAITED(waits_for_writer(warnings));
    clock->advance(std::chrono::minutes(2));
    ASSERT_AWAITED_AT_LEAST(forwarder.dropped().uncontrolled, 1);
    // The first live write waits for a credit, so the next ones spill.
    constexpr int live = 50;
    for (int i = 0; i < live; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(1000 + i))));
    const auto commits = server->live_commits.load();
    server->allow(100000);
    ASSERT_AWAITED_SAME(server->written.load(), static_cast<size_t>(live));
    ASSERT_LE(server->live_commits.load() - commits, 5);
    ASSERT_LT(forwarder.dropped().uncontrolled, static_cast<size_t>(outage));
    ASSERT_NIL(forwarder.close());
}

/// @brief it should wait held_wait again for a hold of a later outage, after an
/// earlier hold outlasted held_wait.
TEST_F(ForwarderSpoolTest, WaitsAgainForAHoldOfALaterOutage) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    const auto clock = std::make_shared<TestClock>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = this->budget,
         .drop_report_interval = x::telem::HOUR,
         .held_wait = x::telem::MINUTE,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header(),
         .clock = [clock] { return clock->now(); }}
    );
    x::defer::defer release([&server] { server->allow_all(); });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(this->budget->used(), 0);
    server->held_range = true;
    server->allow_all();
    server->restore();
    ASSERT_AWAITED(waits_for_writer(warnings));
    clock->advance(std::chrono::minutes(2));
    ASSERT_AWAITED_SAME(forwarder.dropped().uncontrolled, 3);
    server->lose();
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    for (int i = 3; i < 5; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    // Each backoff spools the queue, so after a whole backoff past the writes, the
    // frames are outage frames and not live frames.
    const auto opens = server->failed_opens.load();
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), opens + 2);
    const auto commits = server->held_commits.load();
    server->restore();
    static_cast<void>(forwarder.retry());
    ASSERT_AWAITED_AT_LEAST(server->held_commits.load(), commits + 2);
    ASSERT_EQ(forwarder.dropped().uncontrolled, 3);
    server->held_range = false;
    ASSERT_AWAITED_SAME(server->persisted_values().size(), 2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{3, 4}));
}

/// @brief it should drop and count the frames of an outage once another writer holds
/// their time range for longer than held_wait.
TEST_F(ForwarderSpoolTest, DropsAnOutageThatAnotherWriterHoldsPastTheWait) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drop_report_interval = x::telem::HOUR,
         .held_wait = 20 * x::telem::MILLISECOND,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    // Each backoff spools the queue, so after a whole backoff past the writes, the
    // frames are outage frames and not live frames.
    const auto opens = server->failed_opens.load();
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), opens + 2);
    server->held_range = true;
    server->allow(1000);
    server->restore();
    ASSERT_AWAITED_SAME(forwarder.dropped().uncontrolled, 3);
    ASSERT_NIL(forwarder.write(stamped(3)));
    ASSERT_AWAITED_SAME(server->written.load(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_TRUE(server->persisted_values().empty());
    ASSERT_EQ(server->written_values(), std::vector<float>{3});
    ASSERT_EQ(this->spooled(), std::vector<float>{});
}

/// @brief it should open the persist only writer of an outage at its first frame, and
/// the live writer with no start, so the live writer claims no time of the outage.
TEST_F(ForwarderSpoolTest, StartsAnOutageReplayAtItsFirstFrame) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = this->budget,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(this->budget->used(), 0);
    server->restore();
    server->allow(1000);
    ASSERT_AWAITED_SAME(server->written.load(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(server->persisted_starts().front(), stamp(0));
    ASSERT_EQ(server->starts().front(), x::telem::Timestamp(0));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep the rest of an outage replay that a Core error stops, and send
/// it in order through the backlog writer of the next open.
TEST_F(ForwarderSpoolTest, KeepsTheRestOfAStoppedOutageReplayFirst) {
    this->reopen({.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    auto closes = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.on_close = [closes] { ++*closes; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    for (int i = 0; i < 4; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_AWAITED_AT_LEAST(closes->load(), 1);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_AT_LEAST(closes->load(), 2);
    server->restore();
    server->allow(2);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->written.load(), 2);
    ASSERT_AWAITED_SAME(server->started.load(), 3);
    server->lose();
    ASSERT_AWAITED_AT_LEAST(closes->load(), 3);
    for (int i = 4; i < 6; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->restore();
    server->allow(1000);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->written.load(), 6);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written_values(), (std::vector<float>{0, 1, 2, 3, 4, 5}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should give the held segments of an outage to the drainer in order when
/// it stops during a backoff.
TEST_F(ForwarderSpoolTest, GivesAnOutageToTheDrainerInOrderOnAStop) {
    this->reopen({.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    auto closes = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .on_close = [closes] { ++*closes; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    for (int i = 0; i < 2; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_AWAITED_AT_LEAST(closes->load(), 1);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_AT_LEAST(closes->load(), 2);
    for (int i = 2; i < 4; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1, 2, 3}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should open the live writer at the newest authority of an outage, and
/// send no authority change of the outage to the Core.
TEST_F(ForwarderSpoolTest, OpensAtTheNewestAuthorityOfAnOutage) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    auto closes = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.on_close = [closes] { ++*closes; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {200}}));
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_AWAITED_AT_LEAST(closes->load(), 1);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_AT_LEAST(closes->load(), 2);
    server->restore();
    server->allow(1000);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->written.load(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(server->authorities().back(), (std::vector<x::control::Authority>{200}));
    ASSERT_EQ(this->spooled(), std::vector<float>{});
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should give the held segments of an outage with authority changes to the
/// drainer in order when it stops during a backoff.
TEST_F(ForwarderSpoolTest, GivesAnOutageWithAuthorityChangesToTheDrainerInOrder) {
    this->reopen({.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    auto closes = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .on_close = [closes] { ++*closes; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_AWAITED_AT_LEAST(closes->load(), 1);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_AT_LEAST(closes->load(), 2);
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {200}}));
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep the order of the frames of an outage with authority changes
/// when its replay fails, and open at the newest authority.
TEST_F(ForwarderSpoolTest, KeepsTheOrderOfAnOutageReplayThatFails) {
    this->reopen({.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    auto closes = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.on_close = [closes] { ++*closes; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {200}}));
    ASSERT_NIL(forwarder.write(frame(2)));
    // Each retry first syncs the one-byte segments of the outage.
    ASSERT_TRUE(this->awaited([&] { return closes->load() >= 1; }, "1 writer closes"));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_TRUE(this->awaited([&] { return closes->load() >= 2; }, "2 writer closes"));
    server->restore();
    server->allow(1);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_TRUE(
        this->awaited([&] { return server->started.load() >= 2; }, "2 writer opens")
    );
    server->lose();
    ASSERT_TRUE(this->awaited([&] { return closes->load() >= 3; }, "3 writer closes"));
    server->restore();
    server->allow(1000);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_TRUE(
        this->awaited([&] { return server->written.load() >= 3; }, "3 written frames")
    );
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(server->authorities().back(), (std::vector<x::control::Authority>{200}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief a forwarder that has lost the Core, with counts of its open callbacks.
struct Reconnect {
    std::shared_ptr<GatedFactory> server = std::make_shared<GatedFactory>();
    std::shared_ptr<std::atomic<int>> opens = std::make_shared<std::atomic<int>>(0);
    std::shared_ptr<std::atomic<int>> closes = std::make_shared<std::atomic<int>>(0);
    std::unique_ptr<Forwarder> forwarder;

    Reconnect(const std::shared_ptr<spool::Spool> &spool, SegmentHeader header) {
        this->server->lose();
        this->forwarder = std::make_unique<Forwarder>(
            this->server,
            synnax::framer::WriterConfig{.channels = {1}},
            ForwarderConfig{
                .on_open = [o = this->opens] { ++*o; },
                .on_close = [c = this->closes] { ++*c; },
                .breaker = {.base_interval = x::telem::HOUR},
                .spool = spool,
                .segment_header = std::move(header),
            }
        );
    }

    /// @brief queues an outage of two frames, with an authority change between them
    /// when changed is true, and reaches the Core again with no write credit, so the
    /// replay waits on its first frame.
    void reconnect(const bool changed) const {
        ASSERT_NIL(this->forwarder->write(frame(0)));
        if (changed)
            ASSERT_NIL(
                this->forwarder->set_authority({.keys = {1}, .authorities = {100}})
            );
        ASSERT_NIL(this->forwarder->write(frame(1)));
        ASSERT_AWAITED_AT_LEAST(this->closes->load(), 1);
        ASSERT_TRUE(this->forwarder->retry());
        ASSERT_AWAITED_AT_LEAST(this->closes->load(), 2);
        this->server->restore();
        ASSERT_TRUE(this->forwarder->retry());
        ASSERT_AWAITED_SAME(this->server->started.load(), 1);
    }
};

/// @brief it should report that it opened with the newest authorities at the open of
/// an outage with no authority change, before its replay ends.
TEST_F(ForwarderSpoolTest, OpensAtOnceAfterAnOutageWithNoChange) {
    Reconnect r(this->spool, segment_header());
    x::defer::defer release([&r] { r.server->allow(1000); });
    r.reconnect(false);
    ASSERT_AWAITED_SAME(r.opens->load(), 1);
    ASSERT_EQ(r.server->written.load(), 0);
    r.server->allow(1000);
    ASSERT_AWAITED_SAME(r.server->written.load(), 2);
    ASSERT_NIL(r.forwarder->close());
}

/// @brief it should report that it opened at the open of an outage with an authority
/// change, before its replay ends, as the live writer opens at the newest authority.
TEST_F(ForwarderSpoolTest, OpensAtOnceAfterAnOutageWithAChange) {
    Reconnect r(this->spool, segment_header());
    x::defer::defer release([&r] { r.server->allow(1000); });
    r.reconnect(true);
    ASSERT_AWAITED_SAME(r.opens->load(), 1);
    ASSERT_EQ(r.server->written.load(), 0);
    ASSERT_EQ(
        r.server->authorities().back(),
        (std::vector<x::control::Authority>{100})
    );
    r.server->allow(1000);
    ASSERT_AWAITED_SAME(r.server->written.load(), 2);
    ASSERT_NIL(r.forwarder->close());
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
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->writes->size(), 3);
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
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->writes->size(), 3);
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
         .spool = this->spool,
         .segment_header = refused_header()}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                const auto shown = warnings->snapshot();
                return std::ranges::any_of(shown, [](const auto &w) {
                    return w.first == "Failed to spool frames" &&
                           w.second.find("Free disk space") != std::string::npos;
                });
            }();
        },
        "[&] { const auto shown = warnings->snapshot(); return std::ranges::any_of(shown, [](const auto &w) { return w.first == \"Failed to spool frames\" && w.second.find(\"Free disk space\") != std::string::npos; }); }()"
    ));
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
         .spool = this->spool,
         .segment_header = refused_header()}
    );
    ASSERT_NIL(forwarder.opened());
    // A write past the budget goes to a spill, which the spool refuses too, so the
    // writes go on until frames drop.
    float value = 0;
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                static_cast<void>(forwarder.write(frame(value++)));
                return forwarder.dropped().total() > 0;
            }();
        },
        "[&] { static_cast<void>(forwarder.write(frame(value++))); return forwarder.dropped().total() > 0; }()"
    ));
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                const auto shown = warnings->snapshot();
                return !shown.empty() &&
                       shown.back().first == "Failed to spool frames" &&
                       shown.back().second.contains("Free disk space") &&
                       shown.back().second.contains("Dropped ");
            }();
        },
        "[&] { const auto shown = warnings->snapshot(); return !shown.empty() && shown.back().first == \"Failed to spool frames\" && shown.back().second.contains(\"Free disk space\") && shown.back().second.contains(\"Dropped \"); }()"
    ));
    static_cast<void>(forwarder.close());
}

/// @brief it should count a frame that the spool refuses once, when the frame leaves
/// the queue.
TEST_F(ForwarderSpoolTest, CountsARefusedFrameOnceWhenItLeavesTheQueue) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = refused_header()}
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
         .spool = this->spool,
         .segment_header = segment_header(),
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

/// @brief it should spool with each frame the channels that its filter dropped, so
/// the drainer sends whole groups.
TEST_F(ForwarderSpoolTest, SpoolsTheChannelsItsFilterDrops) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1, 2}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = pair_header(),
         .filter = drop_second()}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 2; i++)
        ASSERT_NIL(forwarder.write(pair_frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1}));
    ASSERT_EQ(this->dropped(), (std::vector<std::vector<std::uint32_t>>{{2}, {2}}));
}

/// @brief it should spool with a frame that it queued while the Core was reachable the
/// channels that its filter dropped, once the Core is lost.
TEST_F(ForwarderSpoolTest, SpoolsTheChannelsItsFilterDropsFromAQueuedFrame) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1, 2}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = pair_header(),
         .filter = drop_second()}
    );
    ASSERT_NIL(forwarder.write(pair_frame(0)));
    server->await_started(1);
    ASSERT_NIL(forwarder.write(pair_frame(1)));
    server->lose();
    ASSERT_NIL(forwarder.close());
    const auto spooled = this->spooled();
    ASSERT_NE(std::ranges::find(spooled, 1.0F), spooled.end());
    const auto dropped = this->dropped();
    ASSERT_EQ(dropped.size(), spooled.size());
    for (const auto &d: dropped)
        ASSERT_EQ(d, std::vector<std::uint32_t>{2});
}

/// @brief it should spool with each frame the channels that the control state did not
/// let the task write, both from its queue and from a spill.
TEST_F(ForwarderSpoolTest, SpoolsTheChannelsARoutedWriteDidNotKeep) {
    const auto server = std::make_shared<StuckFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1, 2}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .spool = this->spool,
         .segment_header = pair_header()}
    );
    for (int i = 0; i < 10; i++) {
        const auto value = static_cast<float>(i);
        x::telem::Frame kept;
        kept.emplace(1, x::telem::Series(value));
        ASSERT_NIL(forwarder.write(
            pair_frame(value),
            ::driver::control::Routed{.checked = true, .kept = std::move(kept)}
        ));
    }
    ASSERT_NIL(forwarder.close());
    auto spooled = this->spooled();
    std::ranges::sort(spooled);
    ASSERT_EQ(spooled, (std::vector<float>{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}));
    for (const auto &dropped: this->dropped())
        ASSERT_EQ(dropped, std::vector<std::uint32_t>{2});
}

/// @brief it should send an outage through backlog writers on the channels that the
/// authority filter kept, and open a new one when they change.
TEST_F(ForwarderSpoolTest, SendsTheKeptChannelsOfAnOutageThroughTheBacklogWriter) {
    const auto server = factory({freighter::UNREACHABLE});
    const auto dropping = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = trio_header(),
         .filter = drop_second_while(dropping)}
    );
    ASSERT_AWAITED_SAME(server->writer_opens.load(), 1);
    ASSERT_NIL(forwarder.write(trio_frame(0)));
    *dropping = true;
    for (int i = 1; i < 3; i++)
        ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->persisted->size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persist_only_configs.size(), 2);
    ASSERT_EQ(
        server->persist_only_configs.at(0).channels,
        (std::vector<synnax::channel::Key>{1, 2, 3})
    );
    ASSERT_EQ(
        server->persist_only_configs.at(1).channels,
        (std::vector<synnax::channel::Key>{1, 3})
    );
    ASSERT_EQ(server->persisted->at(0).size(), 3);
    for (int i = 1; i < 3; i++)
        ASSERT_EQ(
            *server->persisted->at(i).channels,
            (std::vector<synnax::channel::Key>{1, 3})
        );
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_EQ(this->spooled(), std::vector<float>{});
}

/// @brief it should keep the channels of a new group of an outage when the backlog
/// writer waits for the turn of another forwarder at the first frame of that group.
TEST_F(ForwarderSpoolTest, KeepsANewGroupOfAnOutageThroughAWaitForAnotherForwarder) {
    const auto server = factory({freighter::UNREACHABLE});
    const auto dropping = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = trio_header(),
         .filter = drop_second_while(dropping)}
    );
    ASSERT_AWAITED_SAME(server->writer_opens.load(), 1);
    ASSERT_NIL(forwarder.write(trio_frame(0)));
    *dropping = true;
    ASSERT_NIL(forwarder.write(trio_frame(2)));
    ASSERT_NIL(forwarder.write(trio_frame(4)));
    // Another forwarder has a frame between the first group and the second.
    auto &order = this->spool->order();
    const auto other = order.owner();
    order.mark_segment(1000, other, 1, stamp(1));
    order.set_waiting(other, stamp(1));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->persisted->size(), 1);
    const auto checks = order.checks();
    ASSERT_AWAITED_AT_LEAST(order.checks(), checks + 3);
    ASSERT_EQ(server->persisted->size(), 1);
    order.set_done(other);
    order.remove_segment(1000);
    ASSERT_AWAITED_SAME(server->persisted->size(), 3);
    ASSERT_NIL(forwarder.close());
    const auto &configs = server->persist_only_configs;
    ASSERT_GE(configs.size(), 2);
    ASSERT_EQ(configs.at(0).channels, (std::vector<synnax::channel::Key>{1, 2, 3}));
    for (std::size_t i = 1; i < configs.size(); i++)
        ASSERT_EQ(configs.at(i).channels, (std::vector<synnax::channel::Key>{1, 3}));
    ASSERT_EQ(server->persisted->at(0).size(), 3);
    for (int i = 1; i < 3; i++)
        ASSERT_EQ(
            *server->persisted->at(i).channels,
            (std::vector<synnax::channel::Key>{1, 3})
        );
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_EQ(this->spooled(), std::vector<float>{});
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
         .spool = this->spool,
         .segment_header = segment_header(),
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
    const auto server = std::make_shared<GatedFactory>();
    auto handed_off = std::make_shared<std::atomic<bool>>(false);
    auto entered = std::make_shared<std::promise<void>>();
    auto release = std::make_shared<std::promise<void>>();
    auto released = release->get_future().share();
    auto calls = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header(),
         .filter = [=](const x::telem::Frame &fr) {
             if ((*calls)++ == 0) {
                 entered->set_value();
                 released.wait();
             }
             if (handed_off->load()) return x::telem::Frame();
             return fr.shallow_copy();
         }}
    );
    // The write finds the Core reachable, which then goes away, so the forwarder
    // filters the frame when it stores it.
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    server->lose();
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
    this->reopen({.max_payload = 64});
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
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
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    gate.set_value();
    ASSERT_AWAITED_SAME(server->writes->size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should open at the authority of a change of a spooled backoff, send no
/// change to the Core, and send the frames before it through a persist only writer.
TEST_F(ForwarderSpoolTest, OpensAtTheAuthorityOfASpooledBackoff) {
    const auto server = factory({freighter::UNREACHABLE});
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    std::atomic<size_t> opens = 0;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.on_open = [&] { opens++; },
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {100}}));
    gate.set_value();
    ASSERT_AWAITED_SAME(opens.load(), 1);
    ASSERT_EQ(server->writer_opens.load(), 2);
    ASSERT_EQ(
        server->last_config().authorities,
        (std::vector<x::control::Authority>{100})
    );
    ASSERT_AWAITED_SAME(server->persisted->size(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->authority_changes->size(), 0);
    ASSERT_EQ(server->writes->size(), 0);
    ASSERT_EQ(server->persisted->at(0).at<float>(1, 0), 0);
    ASSERT_EQ(this->spooled(), std::vector<float>{});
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
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_AT_LEAST(syncs->load(), 1);
    const auto before = syncs->load();
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_AWAITED_AT_LEAST(syncs->load(), before + 1);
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
         .spool = this->spool,
         .segment_header = segment_header()}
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

/// @brief it should send the frames past a full queue to the spool instead of
/// dropping them, and deliver every frame to the Core in order once it catches up.
TEST_F(ForwarderSpoolTest, SpillsAFullQueueAndDeliversInOrder) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(server, {.channels = {1}}, this->spilling());
    x::defer::defer release([&server] { server->allow(1000); });
    constexpr int frames = 50;
    spill(forwarder, *server, frames);
    ASSERT_EQ(forwarder.dropped().total(), 0);
    server->allow(frames);
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    std::vector<float> expected(frames);
    for (int i = 0; i < frames; i++)
        expected[i] = static_cast<float>(i);
    ASSERT_EQ(server->written_values(), expected);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(this->spooled(), std::vector<float>{});
}

/// @brief it should give the spilled frames to the drainer of the spool when it stops
/// before it sends them.
TEST_F(ForwarderSpoolTest, SharesItsSpillWhenItStops) {
    const auto server = std::make_shared<StuckFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_NIL(forwarder.close());
    auto spooled = this->spooled();
    std::ranges::sort(spooled);
    ASSERT_EQ(spooled, (std::vector<float>{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should make a write wait while the spill holds spill_size bytes that the
/// disk has not taken, and lose no frame once the disk catches up.
TEST_F(ForwarderSpoolTest, WaitsForTheDiskWhenTheSpillIsFull) {
    const auto server = std::make_shared<GatedFactory>();
    // A frame before the open is backlog, which the budget does not count.
    auto opened = std::make_shared<std::atomic<bool>>(false);
    std::promise<void> disk;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        this->slow_disk(opened, disk.get_future().share())
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED(opened->load());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    constexpr int frames = 20;
    std::atomic<int> returned = 1;
    std::thread writer([&] {
        for (int i = 1; i < frames; i++) {
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
            returned++;
        }
    });
    ASSERT_AWAITED_SAME(returned.load(), 6);
    ASSERT_EQ(returned.load(), 6);
    disk.set_value();
    server->allow(frames);
    writer.join();
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    std::vector<float> expected(frames);
    for (int i = 0; i < frames; i++)
        expected[i] = static_cast<float>(i);
    ASSERT_EQ(server->written_values(), expected);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should end a write that waits for the disk at spill_size on interrupt(),
/// and still deliver every frame.
TEST_F(ForwarderSpoolTest, EndsASpillWaitOnInterrupt) {
    const auto server = std::make_shared<GatedFactory>();
    // A frame before the open is backlog, which the budget does not count.
    auto opened = std::make_shared<std::atomic<bool>>(false);
    std::promise<void> disk;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        this->slow_disk(opened, disk.get_future().share())
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED(opened->load());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    constexpr int frames = 20;
    std::atomic<int> returned = 1;
    std::thread writer([&] {
        for (int i = 1; i < frames; i++) {
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
            returned++;
        }
    });
    ASSERT_AWAITED_SAME(returned.load(), 6);
    forwarder.interrupt();
    ASSERT_AWAITED_SAME(returned.load(), frames);
    writer.join();
    disk.set_value();
    server->allow(frames);
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep the frames of a spill that the spool refuses while the Core
/// is reachable, and make later writes wait for the Core, so the Core gets every
/// frame in order.
TEST_F(ForwarderSpoolTest, KeepsASpillThatTheSpoolRefusesForAReachableCore) {
    const auto server = std::make_shared<GatedFactory>();
    auto refusals = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .spool = this->spool,
         .segment_header = [refusals] {
             ++*refusals;
             return refusal();
         }}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    constexpr size_t frames = 20;
    // Once the spool refuses, the writes wait for the Core.
    std::thread writes([&forwarder] {
        for (size_t i = 1; i < frames; i++)
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    });
    // The first call is the claim at the open, before the spill.
    ASSERT_AWAITED_AT_LEAST(refusals->load(), 2);
    server->allow(frames);
    writes.join();
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(std::ranges::is_sorted(server->written_values()));
}

/// @brief it should spool the frames after a spill that the spool refused in a new
/// spill while the Core refuses its subject.
TEST_F(ForwarderSpoolTest, SpoolsTheFramesAfterARefusedSpillWhileItsSubjectIsTaken) {
    const auto server = std::make_shared<GatedFactory>();
    auto calls = std::make_shared<std::atomic<int>>(0);
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget,
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = refused_first_spill(calls)}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    // The writes fill the queue and start a spill that the spool refuses. A write
    // after the refusal waits for the Core.
    std::atomic<int> written = 1;
    std::atomic<bool> stop = false;
    std::thread writes([&] {
        while (!stop) {
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(written.load()))));
            ++written;
        }
    });
    ASSERT_AWAITED_SAME(budget->waiting(), 1);
    stop = true;
    server->lose(x::errors::SUBJECT_TAKEN);
    writes.join();
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    const int first = written.load();
    for (int i = first; i < first + 10; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    static_cast<void>(forwarder.close());
    const auto spooled = this->spooled();
    for (int i = first; i < first + 10; i++)
        ASSERT_EQ(std::ranges::count(spooled, static_cast<float>(i)), 1);
    ASSERT_EQ(forwarder.dropped().unspooled, 0);
}

/// @brief it should start no more spills once the spool refuses one while the Core is
/// unreachable, and count each later write to a full queue as dropped.
TEST_F(ForwarderSpoolTest, DropsInPlaceOfNewSpillsOnceTheSpoolRefusesDuringAnOutage) {
    const auto server = std::make_shared<GatedFactory>();
    // The Core refuses the subject, so the queue stays full for the Core.
    server->lose(x::errors::SUBJECT_TAKEN);
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget,
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = refused_header()}
    );
    // Frames 0 to 3 fill the queue, and frame 4 starts a spill that the spool refuses.
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(forwarder.dropped().unspooled, 1);
    for (int i = 5; i < 50; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_EQ(forwarder.dropped().full, 45);
    ASSERT_LE(budget->used(), 4 * FRAME_SIZE + SPILL_OVERHEAD);
    static_cast<void>(forwarder.close());
    ASSERT_EQ(forwarder.dropped().unspooled, 1);
    ASSERT_EQ(forwarder.dropped().total(), 50);
}

/// @brief it should spool the frames of a spill that the spool refused once the Core
/// is lost, and count none of them as dropped.
TEST_F(ForwarderSpoolTest, SpoolsTheRefusedFramesOfASpillOnceTheCoreIsLost) {
    const auto server = std::make_shared<GatedFactory>();
    auto calls = std::make_shared<std::atomic<int>>(0);
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget,
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = refused_first_spill(calls)}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    // The spool refuses the spill, and a write after the refusal waits for the Core.
    std::atomic<int> written = 1;
    std::atomic<bool> stop = false;
    std::thread writes([&] {
        while (!stop) {
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(written.load()))));
            ++written;
        }
    });
    ASSERT_AWAITED_SAME(budget->waiting(), 1);
    stop = true;
    server->lose();
    writes.join();
    ASSERT_NIL(forwarder.close());
    auto spooled = this->spooled();
    std::ranges::sort(spooled);
    std::vector<float> want;
    want.reserve(written.load());
    for (int i = 0; i < written.load(); i++)
        want.push_back(static_cast<float>(i));
    ASSERT_EQ(spooled, want);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep the refused frames of a spill for the Core while the spool
/// is full during an outage, and count none of them as dropped.
TEST_F(ForwarderSpoolTest, KeepsTheRefusedFramesOfASpillWhileTheSpoolIsFull) {
    const auto server = std::make_shared<GatedFactory>();
    // The headers that the spool takes before it is full again. The first is the
    // claim at the open, before the spill.
    auto takes = std::make_shared<std::atomic<int>>(1);
    auto refusals = std::make_shared<std::atomic<int>>(0);
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget,
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = [takes, refusals, header = segment_header()] {
             if (takes->load() > 0) {
                 --*takes;
                 return header();
             }
             ++*refusals;
             return refusal();
         }}
    );
    // A failed check must not leave the forwarder thread waiting for the Core.
    x::defer::defer release([&server] { server->allow(1'000'000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    // The writes fill the queue and start a spill that the spool refuses. A write
    // after the refusal waits for the Core until interrupt() ends the wait.
    std::atomic<int> written = 1;
    std::atomic<bool> stop = false;
    std::thread writes([&] {
        while (!stop) {
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(written.load()))));
            ++written;
        }
    });
    ASSERT_AWAITED_SAME(budget->waiting(), 1);
    stop = true;
    forwarder.interrupt();
    writes.join();
    // The write that waits started no second spill.
    ASSERT_EQ(refusals->load(), 1);
    // The spool takes the queued frames before the spill, then refuses the spill.
    const auto before = refusals->load();
    *takes = 1;
    server->lose();
    ASSERT_AWAITED_SAME(takes->load(), 0);
    ASSERT_AWAITED_AT_LEAST(refusals->load(), before + 1);
    ASSERT_EQ(forwarder.dropped().total(), 0);
    server->restore();
    server->allow(written.load());
    *takes = 1;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->written.load(), static_cast<size_t>(written.load()));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(std::ranges::is_sorted(server->written_values()));
}

/// @brief it should spill again once it sends the frames that the spool refused, and
/// deliver every frame in order.
TEST_F(ForwarderSpoolTest, SpillsAgainOnceItSendsTheRefusedFrames) {
    const auto server = std::make_shared<GatedFactory>();
    auto calls = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .spool = this->spool,
         .segment_header = refused_first_spill(calls)}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    constexpr size_t frames = 20;
    std::thread writes([&forwarder] {
        for (size_t i = 1; i < frames; i++)
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    });
    ASSERT_AWAITED_AT_LEAST(calls->load(), 2);
    server->allow(frames);
    writes.join();
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.write(frame(static_cast<float>(frames))));
    ASSERT_AWAITED_SAME(server->started.load(), frames + 1);
    std::thread more([&forwarder] {
        for (size_t i = frames + 1; i < 2 * frames; i++)
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    });
    server->allow(frames);
    more.join();
    ASSERT_AWAITED_SAME(server->written.load(), 2 * frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(std::ranges::is_sorted(server->written_values()));
}

/// @brief it should show a failed sync at the close of a spill segment on the task
/// status, and send the frames of the segment to the Core.
TEST_F(ForwarderSpoolTest, ShowsASpillSyncThatFailsAtClose) {
    // The spill fits in one segment, so its first sync is the one at its close.
    const auto syncs = this->reopen_failing_sync(0);
    const auto server = std::make_shared<GatedFactory>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(server, {.channels = {1}}, this->spilling(record(warnings)));
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    *syncs = 0;
    constexpr size_t frames = 20;
    for (size_t i = 1; i < frames; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->allow(frames);
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_AWAITED(warned(
        *warnings,
        "Failed to store spooled frames",
        "Frames written while the queue was full"
    ));
    ASSERT_GE(syncs->load(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(std::ranges::is_sorted(server->written_values()));
}

/// @brief it should show the drop count with a failed close of a spill segment, so
/// the status does not hide the loss.
TEST_F(ForwarderSpoolTest, ShowsTheDropCountWithAFailedSpillClose) {
    // The spill fits in one segment, so its first sync is the one at its close.
    const auto syncs = this->reopen_failing_sync(0);
    const auto server = std::make_shared<GatedFactory>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(server, {.channels = {1}}, this->spilling(record(warnings)));
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    *syncs = 0;
    constexpr size_t frames = 20;
    for (size_t i = 1; i < frames; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    // The commits of the replay lack control, so its frames drop.
    server->uncontrolled = true;
    server->allow(frames);
    ASSERT_AWAITED(forwarder.dropped().uncontrolled > 0);
    ASSERT_AWAITED(std::ranges::any_of(warnings->snapshot(), [](const auto &w) {
        return w.first == "Failed to store spooled frames" &&
               w.second.starts_with("Frames written while the queue was full") &&
               w.second.contains("because the task lacked control");
    }));
    static_cast<void>(forwarder.close());
}

/// @brief it should keep a failed close of a spill segment on the task status after
/// a later outage segment closes.
TEST_F(ForwarderSpoolTest, KeepsAFailedSpillCloseAfterAnOutageSegment) {
    // The spill fits in one segment, so its first sync is the one at its close.
    const auto syncs = this->reopen_failing_sync(0);
    const auto server = std::make_shared<GatedFactory>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(server, {.channels = {1}}, this->spilling(record(warnings)));
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    *syncs = 0;
    constexpr size_t frames = 20;
    for (size_t i = 1; i < frames; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->allow(frames);
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_AWAITED(warned(*warnings, "Failed to store spooled frames"));
    server->lose();
    ASSERT_NIL(forwarder.write(frame(static_cast<float>(frames))));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    const auto shown = warnings->snapshot();
    ASSERT_FALSE(shown.empty());
    ASSERT_EQ(shown.back().first, "Failed to store spooled frames");
}

/// @brief it should send a spilled frame whose sync fails in its write to a reachable
/// Core, so no frame drops.
TEST_F(ForwarderSpoolTest, SendsASpillFrameWhoseSyncFailsInItsWrite) {
    // With one byte segments, each spill frame starts a segment and syncs in its
    // write. From 0 on, it counts the syncs and fails the first.
    const auto syncs = this->reopen_failing_sync(0, {.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(server, {.channels = {1}}, this->spilling());
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    *syncs = 0;
    constexpr size_t frames = 20;
    // Once the spool refuses, the writes wait for the Core.
    std::thread writes([&forwarder] {
        for (size_t i = 1; i < frames; i++)
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    });
    ASSERT_AWAITED_AT_LEAST(syncs->load(), 1);
    server->allow(frames);
    writes.join();
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(std::ranges::is_sorted(server->written_values()));
}

/// @brief it should count a spilled frame whose sync fails after the segment takes it
/// as stored, so a reachable Core gets the frame once, from the segment.
TEST_F(ForwarderSpoolTest, SendsASpillFrameOnceWhoseSyncFailsAfterIt) {
    // With one byte segments, each spill segment syncs after its header and after its
    // frame. From 0 on, it counts the syncs and fails the second, the one after the
    // first spilled frame.
    const auto syncs = this->reopen_failing_sync(1, {.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(server, {.channels = {1}}, this->spilling(record(warnings)));
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    *syncs = 0;
    constexpr size_t frames = 20;
    std::thread writes([&forwarder] {
        for (size_t i = 1; i < frames; i++)
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    });
    ASSERT_AWAITED_AT_LEAST(syncs->load(), 2);
    server->allow(1000);
    writes.join();
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    std::vector<float> want(frames);
    for (size_t i = 0; i < frames; i++)
        want[i] = static_cast<float>(i);
    ASSERT_EQ(server->written_values(), want);
    // The Core gets each frame once.
    ASSERT_EQ(server->started.load(), frames);
    ASSERT_TRUE(warned(*warnings, "Failed to store spooled frames"));
}

/// @brief it should give the drainer a replayed spill segment that fails to remove,
/// with its read offset at its end, so the segment is not held for good and its
/// frames do not go to the Core again.
TEST_F(ForwarderSpoolTest, GivesTheDrainerASpillSegmentThatFailsToRemove) {
    auto refuse = std::make_shared<std::atomic<bool>>(true);
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir,
            .disk = {.remove = [refuse](const std::filesystem::path &path) {
                if (*refuse && path.extension() == ".seg")
                    return x::errors::Error("test.disk", "file is open");
                return x::fs::remove(path);
            }},
        })
    );
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(server, {.channels = {1}}, this->spilling());
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    constexpr size_t frames = 20;
    for (size_t i = 1; i < frames; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->allow(1000);
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    const auto keys = this->spool->segments();
    ASSERT_EQ(keys.size(), 1);
    {
        const auto reader = ASSERT_NIL_P(this->spool->open_reader(keys[0]));
        const auto fr = ASSERT_NIL_P(reader->read());
        ASSERT_FALSE(fr.has_value());
    }
    *refuse = false;
    ASSERT_NIL(this->spool->remove(keys[0]));
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should end a spill at an authority change, so the Core gets the change
/// between the spilled frames and the frames after it.
TEST_F(ForwarderSpoolTest, EndsASpillAtAnAuthorityChange) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(server, {.channels = {1}}, this->spilling());
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    for (int i = 1; i < 10; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {100}}));
    for (int i = 10; i < 12; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->allow(1000);
    ASSERT_AWAITED_SAME(server->written.load(), 12);
    ASSERT_NIL(forwarder.close());
    const std::vector<float>
        expected{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, GatedFactory::AUTHORITY_MARK, 10, 11};
    ASSERT_EQ(server->written_values(), expected);
}

/// @brief it should give its spill to the drainer when the Core is lost before the
/// spill goes to the Core.
TEST_F(ForwarderSpoolTest, SharesItsSpillWhenTheCoreIsLost) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    constexpr int frames = 20;
    spill(forwarder, *server, frames);
    server->lose();
    ASSERT_NIL(forwarder.close());
    auto spooled = this->spooled();
    std::ranges::sort(spooled);
    std::vector<float> expected(frames);
    for (int i = 0; i < frames; i++)
        expected[i] = static_cast<float>(i);
    ASSERT_EQ(spooled, expected);
    ASSERT_EQ(server->written.load(), 0);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should give the unsent part of its spill to the drainer when the Core is
/// lost during the replay, so no frame is lost.
TEST_F(ForwarderSpoolTest, SharesTheRestOfAReplayWhenTheCoreIsLost) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    constexpr int frames = 20;
    spill(forwarder, *server, frames);
    server->allow(8);
    ASSERT_AWAITED_SAME(server->written.load(), 8);
    server->lose();
    ASSERT_NIL(forwarder.close());
    std::set<float> delivered;
    for (const auto v: server->written_values())
        delivered.insert(v);
    for (const auto v: this->spooled())
        delivered.insert(v);
    ASSERT_EQ(delivered.size(), frames);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should give the rest of a replay to the drainer when the drain deadline
/// passes during it.
TEST_F(ForwarderSpoolTest, SharesTheRestOfAReplayAtTheDrainDeadline) {
    this->reopen({.segment_bytes = 1, .disk = FREE_DISK});
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .drain_timeout = x::telem::TimeSpan(0),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(frame(0)));
    server->await_started(1);
    constexpr int frames = 20;
    for (int i = 1; i < frames; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    // The gate lets 8 writes through, so the replay waits at the ninth.
    server->allow(8);
    server->await_started(9);
    std::thread closer([&forwarder] { ASSERT_NIL(forwarder.close()); });
    server->await_cancelled();
    server->allow(1);
    closer.join();
    EXPECT_EQ(server->written.load(), 9);
    std::set<float> delivered;
    for (const auto v: server->written_values())
        delivered.insert(v);
    for (const auto v: this->spooled())
        delivered.insert(v);
    ASSERT_EQ(delivered.size(), frames);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should mark the frames that a lost replay sent since its last commit, so
/// the drainer counts their overlap refusal as delivered.
TEST_F(ForwarderSpoolTest, MarksTheUnconfirmedFramesOfALostReplay) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .commit_interval = x::telem::HOUR,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    constexpr int frames = 20;
    spill(forwarder, *server, frames);
    server->allow(8);
    ASSERT_AWAITED_SAME(server->written.load(), 8);
    server->lose();
    ASSERT_NIL(forwarder.close());
    const auto written = server->written_values();
    const std::set<float> sent(written.begin(), written.end());
    size_t marked = 0;
    for (const auto key: this->spool->segments()) {
        const auto reader = ASSERT_NIL_P(this->spool->open_reader(key));
        while (true) {
            const auto fr = ASSERT_NIL_P(reader->read());
            if (!fr.has_value()) break;
            const auto value = fr.value().at<float>(1, 0);
            if (sent.contains(value)) {
                EXPECT_TRUE(reader->sent(reader->offset())) << value;
                marked++;
            }
        }
    }
    EXPECT_GT(marked, 0);
}

#ifndef _WIN32
// Windows has no file permission that keeps the replay from reading the segment.
/// @brief it should stop a replay at a spill segment that it cannot read, so no later
/// frame reaches the Core before the frames of that segment.
TEST_F(ForwarderSpoolTest, StopsAReplayAtAnUnreadSegment) {
    this->reopen({.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    // A frame before the open is backlog, which the budget does not count.
    auto opened = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .on_open = [opened] { *opened = true; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED(opened->load());
    constexpr int frames = 12;
    spill(forwarder, *server, frames);
    // A full segment closes, so the replay opens it later.
    const auto first = this->dir / "0.seg";
    ASSERT_TRUE(this->awaited(
        [&] { return std::filesystem::exists(this->dir / "1.seg"); },
        "segment 1.seg"
    ));
    std::filesystem::permissions(first, std::filesystem::perms::none);
    server->allow(1000);
    std::this_thread::sleep_for(std::chrono::milliseconds(200));
    ASSERT_NIL(forwarder.close());
    std::filesystem::permissions(first, std::filesystem::perms::owner_all);
    const auto written = server->written_values();
    for (size_t i = 0; i < written.size(); i++)
        ASSERT_EQ(written[i], static_cast<float>(i));
    std::set<float> delivered(written.begin(), written.end());
    for (const auto v: this->spooled())
        delivered.insert(v);
    ASSERT_EQ(delivered.size(), frames);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}
#endif

#ifndef _WIN32
// Windows cannot move a segment that the spool holds open.
/// @brief it should give a spill segment that it cannot read to the drainer after
/// read_attempts tries, and send the rest of the spill as backlog.
TEST_F(ForwarderSpoolTest, GivesAnUnreadSegmentToTheDrainer) {
    this->reopen({.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    // A frame before the open is backlog, which the budget does not count.
    auto opened = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .on_open = [opened] { *opened = true; },
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header(),
         .read_attempts = 3}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED(opened->load());
    constexpr int frames = 12;
    spill(forwarder, *server, frames, stamped);
    // The second spill segment holds frame 5.
    const auto first = this->dir / "1.seg";
    ASSERT_TRUE(this->awaited(
        [&] { return std::filesystem::exists(this->dir / "2.seg"); },
        "segment 2.seg"
    ));
    hide_segment(first);
    server->allow(1000);
    // The replay starts once the spill thread syncs each of its one-frame segments.
    ASSERT_AWAITED_SAME(server->written.load(), frames - 1);
    ASSERT_NIL(forwarder.close());
    restore_segment(first);
    std::vector<float> expected;
    for (int i = 0; i < frames; i++)
        if (i != 5) expected.push_back(static_cast<float>(i));
    auto values = server->written_values();
    std::ranges::sort(values);
    ASSERT_EQ(values, expected);
    ASSERT_EQ(this->spool->segments(), std::vector<std::uint64_t>{1});
    ASSERT_EQ(this->spooled(), std::vector<float>{5});
    ASSERT_EQ(
        server->starts(),
        (std::vector{x::telem::Timestamp(0), x::telem::Timestamp(0)})
    );
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should send the rest of a spill through the next live writer when it gives
/// a segment of the spill to the drainer.
TEST_F(ForwarderSpoolTest, SendsTheRestOfASpillAfterAGivenSegment) {
    this->reopen({.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    auto opened = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .on_open = [opened] { *opened = true; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header(),
         .read_attempts = 1}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED(opened->load());
    constexpr int frames = 12;
    spill(forwarder, *server, frames, stamped);
    // The second spill segment holds frame 5.
    const auto first = this->dir / "1.seg";
    ASSERT_TRUE(this->awaited(
        [&] { return std::filesystem::exists(this->dir / "2.seg"); },
        "segment 2.seg"
    ));
    hide_segment(first);
    server->allow(1000);
    ASSERT_AWAITED_SAME(server->written.load(), frames - 1);
    ASSERT_NIL(forwarder.close());
    restore_segment(first);
    std::vector<float> expected;
    for (int i = 0; i < frames; i++)
        if (i != 5) expected.push_back(static_cast<float>(i));
    ASSERT_EQ(server->written_values(), expected);
    ASSERT_TRUE(server->persisted_values().empty());
    ASSERT_EQ(
        server->starts(),
        (std::vector{x::telem::Timestamp(0), x::telem::Timestamp(0)})
    );
    ASSERT_EQ(this->spooled(), std::vector<float>{5});
    ASSERT_EQ(forwarder.dropped().total(), 0);
}
#endif

/// @brief it should set aside a spill segment that fails its checks, and replay the
/// segments after it.
TEST_F(ForwarderSpoolTest, SetsAsideABadSpillSegment) {
    this->reopen({.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    // A frame before the open is backlog, which the budget does not count.
    auto opened = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .on_open = [opened] { *opened = true; },
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header(),
         .read_attempts = 3}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED(opened->load());
    constexpr int frames = 12;
    spill(forwarder, *server, frames, stamped);
    // The second spill segment holds frame 5.
    const auto first = this->dir / "1.seg";
    ASSERT_TRUE(this->awaited(
        [&] { return std::filesystem::exists(this->dir / "2.seg"); },
        "segment 2.seg"
    ));
    {
        std::fstream file(first, std::ios::in | std::ios::out | std::ios::binary);
        file.write("bad!", 4);
    }
    server->allow(1000);
    // The replay starts once the spill thread syncs each of its one-frame segments.
    ASSERT_AWAITED_SAME(server->written.load(), frames - 1);
    ASSERT_NIL(forwarder.close());
    std::vector<float> expected;
    for (int i = 0; i < frames; i++)
        if (i != 5) expected.push_back(static_cast<float>(i));
    ASSERT_EQ(server->written_values(), expected);
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_TRUE(std::filesystem::exists(this->dir / "1.seg.bad"));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

#ifndef _WIN32
// Windows cannot move a segment that a writer holds open.
/// @brief it should open the live writer with no start when it gives the outage
/// segment to the drainer, so the drainer can write it.
TEST_F(ForwarderSpoolTest, OpensWithNoStartWhenItGivesTheOutageToTheDrainer) {
    const auto first = this->dir / "0.seg";
    // The outage segment holds its frames in memory until it ends, so the spec hides it
    // at the sync of its end. The open file still takes writes.
    auto armed = std::make_shared<std::atomic<bool>>(false);
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir,
            .on_sync = [armed, first](const x::errors::Error &err) {
                if (armed->exchange(false)) hide_segment(first);
                return err;
            },
        })
    );
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header(),
         .read_attempts = 1}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    x::defer::defer restore([&first] { restore_segment(first); });
    ASSERT_NIL(forwarder.write(stamped(0)));
    ASSERT_TRUE(this->awaited(
        [&] { return std::filesystem::exists(first); },
        "the first segment file"
    ));
    armed->store(true);
    server->restore();
    server->allow(1000);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(this->spool->segments().size(), 1);
    ASSERT_NIL(forwarder.write(stamped(5)));
    ASSERT_AWAITED_SAME(server->written.load(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->starts(), std::vector{x::telem::Timestamp(0)});
    ASSERT_EQ(server->written_values(), std::vector<float>{5});
}
#endif

/// @brief it should commit a replay on the Core once commit_interval passes, so the
/// rest of the replay starts after the confirmed frames.
TEST_F(ForwarderSpoolTest, ResumesAReplayAfterItsLastCommit) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .commit_interval = x::telem::TimeSpan(0),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    constexpr int frames = 20;
    spill(forwarder, *server, frames);
    server->allow(12);
    ASSERT_AWAITED_SAME(server->written.load(), 12);
    server->lose();
    ASSERT_NIL(forwarder.close());
    const auto written = server->written_values();
    const auto committed = server->committed.load();
    ASSERT_GT(committed, 0);
    const std::set<float> confirmed(
        written.begin(),
        written.begin() + static_cast<std::ptrdiff_t>(committed)
    );
    std::set<float> delivered(written.begin(), written.end());
    for (const auto v: this->spooled()) {
        ASSERT_FALSE(confirmed.contains(v)) << v;
        delivered.insert(v);
    }
    ASSERT_EQ(delivered.size(), frames);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should commit a replay on the Core once commit_frames frames go out, so
/// the rest of the replay starts after the confirmed frames before commit_interval
/// passes.
TEST_F(ForwarderSpoolTest, CommitsAReplayAfterCommitFramesFrames) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .commit_interval = x::telem::HOUR,
         .commit_frames = 2,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    constexpr int frames = 20;
    spill(forwarder, *server, frames);
    server->allow(12);
    ASSERT_AWAITED_SAME(server->written.load(), 12);
    server->lose();
    ASSERT_NIL(forwarder.close());
    const auto written = server->written_values();
    const auto committed = server->committed.load();
    // The last commit came at most two frames before the loss.
    ASSERT_GE(committed, written.size() - 2);
    const std::set<float> confirmed(
        written.begin(),
        written.begin() + static_cast<std::ptrdiff_t>(committed)
    );
    std::set<float> delivered(written.begin(), written.end());
    for (const auto v: this->spooled()) {
        ASSERT_FALSE(confirmed.contains(v)) << v;
        delivered.insert(v);
    }
    ASSERT_EQ(delivered.size(), frames);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should count the frames of a replay commit that lacks control as dropped,
/// and go on with the replay.
TEST_F(ForwarderSpoolTest, CountsAnUncontrolledReplayCommitAsDropped) {
    const auto server = std::make_shared<GatedFactory>();
    server->uncontrolled = true;
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .commit_interval = x::telem::TimeSpan(0),
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    constexpr int frames = 20;
    spill(forwarder, *server, frames);
    server->allow(1000);
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    // The running task status shows the drops before the stop.
    ASSERT_AWAITED(warned(*warnings, "Dropped frames"));
    ASSERT_NIL(forwarder.close());
    const auto dropped = forwarder.dropped();
    EXPECT_GT(dropped.uncontrolled, 0);
    EXPECT_EQ(dropped.total(), dropped.uncontrolled);
    EXPECT_TRUE(this->spool->segments().empty());
}

#ifndef _WIN32
// Windows has no file permission that keeps the replay from reading the segment.
/// @brief it should keep a spill that a Core error stops, and send the rest of it
/// through the backlog writer of the next open.
TEST_F(ForwarderSpoolTest, ReplaysTheRestOfASpillThroughTheNextWriter) {
    this->reopen({.segment_bytes = 1});
    const auto server = std::make_shared<GatedFactory>();
    // A frame before the open is backlog, which the budget does not count.
    auto opened = std::make_shared<std::atomic<bool>>(false);
    auto closes = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .on_open = [opened] { *opened = true; },
         .on_close = [closes] { ++*closes; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED(opened->load());
    constexpr int frames = 12;
    spill(forwarder, *server, frames);
    const auto first = this->dir / "0.seg";
    ASSERT_TRUE(this->awaited(
        [&] { return std::filesystem::exists(this->dir / "1.seg"); },
        "segment 1.seg"
    ));
    std::filesystem::permissions(first, std::filesystem::perms::none);
    server->allow(1000);
    // The replay starts once the spill thread syncs each of its one-frame segments.
    ASSERT_AWAITED_SAME(closes->load(), 1);
    ASSERT_EQ(server->written.load(), 4);
    ASSERT_TRUE(this->spool->segments().empty());
    std::filesystem::permissions(first, std::filesystem::perms::owner_all);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    std::vector<float> expected(frames);
    for (int i = 0; i < frames; i++)
        expected[i] = static_cast<float>(i);
    ASSERT_EQ(server->written_values(), expected);
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}
#endif

/// @brief it should count a replayed frame that the Core refuses as an overlap of a
/// frame that an earlier writer sent as delivered, and go on after it.
TEST_F(ForwarderSpoolTest, GoesOnAfterAnOverlapOfSentFrames) {
    const auto server = std::make_shared<GatedFactory>();
    auto closes = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .commit_interval = x::telem::HOUR,
         .on_close = [closes] { ++*closes; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    constexpr int frames = 20;
    spill(forwarder, *server, frames);
    server->allow(8);
    ASSERT_AWAITED_SAME(server->written.load(), 8);
    server->lose();
    ASSERT_AWAITED_SAME(closes->load(), 1);
    server->restore();
    server->allow(1000);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->written_values().size(), frames);
    ASSERT_NIL(forwarder.close());
    std::vector<float> expected(frames);
    for (int i = 0; i < frames; i++)
        expected[i] = static_cast<float>(i);
    ASSERT_EQ(server->written_values(), expected);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should send the segments that its task left before a restart through a
/// persist only writer beside its first writer, and leave the segments of other tasks.
TEST_F(ForwarderSpoolTest, SendsTheSegmentsOfItsTaskFromBeforeARestart) {
    const auto header = task_header();
    auto other = header;
    other.task = x::uuid::create();
    const auto write_segment = [&](const spool::Header &h, const float value) {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(h));
        ASSERT_NIL(writer->write(frame(value)));
        ASSERT_NIL(writer->close());
    };
    write_segment(header, 100);
    write_segment(other, 200);
    write_segment(header, 101);
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->written.load(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{100, 101}));
    ASSERT_EQ(server->written.load(), 3);
    ASSERT_EQ(this->spooled(), std::vector<float>{200});
}

/// @brief it should send the segments that its task left before a restart in the order
/// of their first frames, not the order the spool opened them, as when a spill opened
/// its segment before the outage segment that holds older frames.
TEST_F(ForwarderSpoolTest, SendsTheSegmentsOfItsTaskInTheOrderOfTheirFrames) {
    const auto header = task_header();
    for (const float value: {200.0f, 100.0f}) {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        ASSERT_NIL(writer->write(stamped(value)));
        ASSERT_NIL(writer->close());
    }
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(300)));
    ASSERT_AWAITED_SAME(server->written.load(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{100, 200}));
    ASSERT_EQ(server->persisted_starts().front(), stamp(100));
}

/// @brief it should claim the segments that its task left before a restart once its
/// first open gets the channels, and send them through a persist only writer at the
/// oldest claimed frame.
TEST_F(ForwarderSpoolTest, ClaimsTheSegmentsOfItsTaskOnceTheFirstOpenGetsChannels) {
    const auto header = task_header();
    {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        ASSERT_NIL(writer->write(stamped(100)));
        ASSERT_NIL(writer->close());
    }
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = [header, server] {
             if (server->starts().empty())
                 return std::pair<spool::Header, x::errors::Error>{
                     {},
                     x::errors::Error(spool::BASE_ERROR, "no channels yet")
                 };
             return std::pair<spool::Header, x::errors::Error>{header, x::errors::NIL};
         }}
    );
    ASSERT_NIL(forwarder.write(stamped(0)));
    ASSERT_AWAITED_SAME(server->written.load(), 2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), std::vector<float>{100});
    ASSERT_EQ(server->starts(), std::vector{x::telem::Timestamp(0)});
    ASSERT_EQ(server->persisted_starts(), std::vector{stamp(100)});
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should go on when the Core already holds the first frames of a segment
/// that its task left before a restart, and count them as delivered.
TEST_F(ForwarderSpoolTest, GoesOnPastFramesTheCoreHoldsAfterARestart) {
    const auto header = task_header();
    write_segment(*this->spool, header, 4);
    const auto server = std::make_shared<GatedFactory>();
    server->hold({0, 1}, stamp(1));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(4)));
    ASSERT_AWAITED_SAME(server->written_values().size(), 5);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{2, 3}));
    auto values = server->written_values();
    std::ranges::sort(values);
    ASSERT_EQ(values, (std::vector<float>{0, 1, 2, 3, 4}));
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should send again a live frame that the Core took on the wire but did not
/// store before a transient error, as when the Core shuts down, so no frame is lost.
TEST_F(ForwarderSpoolTest, ResendsALiveFrameThatTheCoreLostAtATransientError) {
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}, .time_groups = {{1}}},
        {.commit_frames = 1,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = fixed_header(timed_header()),
         .read_times = server->read_times()}
    );
    ASSERT_NIL(forwarder.write(timed(0)));
    ASSERT_AWAITED_SAME(server->committed.load(), 1);
    server->lose_next_write = true;
    ASSERT_NIL(forwarder.write(timed(1)));
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    server->restore();
    ASSERT_NIL(forwarder.write(timed(2)));
    ASSERT_AWAITED_SAME(server->written_values().size(), 3);
    ASSERT_NIL(forwarder.close());
    auto values = server->written_values();
    std::ranges::sort(values);
    ASSERT_EQ(values, (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should not send again a live frame that the Core stored before a
/// transient error ended the writer with no confirmed commit.
TEST_F(ForwarderSpoolTest, SkipsALiveFrameThatTheCoreStoredBeforeATransientError) {
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}, .time_groups = {{1}}},
        {.commit_frames = 1,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = fixed_header(timed_header()),
         .read_times = server->read_times()}
    );
    ASSERT_NIL(forwarder.write(timed(0)));
    ASSERT_AWAITED_SAME(server->committed.load(), 1);
    server->lose_after_next_write = true;
    ASSERT_NIL(forwarder.write(timed(1)));
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    server->restore();
    ASSERT_NIL(forwarder.write(timed(2)));
    ASSERT_AWAITED_SAME(server->written_values().size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_TRUE(this->spool->segments().empty());
    auto values = server->written_values();
    std::ranges::sort(values);
    ASSERT_EQ(values, (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should count as unconfirmed, in the total too, a live frame that the Core
/// did not confirm before a transient error ended the writer, when it has no spool to
/// send it again from.
TEST(ForwarderTest, CountsAnUnconfirmedLiveFrameOnATransientErrorWithNoSpool) {
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.commit_frames = 1, .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->committed.load(), 1);
    server->lose_after_next_write = true;
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_AWAITED_SAME(forwarder.dropped().unconfirmed, 1);
    server->restore();
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_AWAITED_SAME(server->written_values().size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(forwarder.dropped().failed, 0);
    ASSERT_EQ(forwarder.dropped().total(), 1);
}

/// @brief it should count as failed the live frames that the Core did not confirm
/// before a permanent error stopped the forwarder, with the frames it still holds.
TEST(ForwarderTest, CountsUnconfirmedLiveFramesAsFailedOnAPermanentError) {
    const auto server = std::make_shared<GatedFactory>();
    server->allow(2);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.commit_interval = x::telem::HOUR, .commit_frames = 1000}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_AWAITED_SAME(server->written.load(), 2);
    server->lose(x::errors::INTERNAL);
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_AWAITED_SAME(forwarder.dropped().failed, 3);
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::INTERNAL);
    ASSERT_EQ(server->live_commits.load(), 0);
    ASSERT_EQ(forwarder.dropped().unconfirmed, 0);
    ASSERT_EQ(forwarder.dropped().total(), 3);
}

/// @brief it should count as stopped the live frames that the Core did not confirm
/// when a Core error after the drain deadline ends the writer, and it has no spool to
/// keep them in.
TEST(ForwarderTest, CountsUnconfirmedLiveFramesAsStoppedAfterTheDrainDeadline) {
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .commit_interval = x::telem::HOUR,
         .commit_frames = 1000}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_AWAITED_SAME(server->written.load(), 1);
    ASSERT_NIL(forwarder.write(frame(1)));
    server->await_started(2);
    std::thread closer([&forwarder] { ASSERT_NIL(forwarder.close()); });
    server->await_cancelled();
    server->lose();
    closer.join();
    ASSERT_EQ(server->live_commits.load(), 0);
    ASSERT_EQ(forwarder.dropped().unconfirmed, 0);
    ASSERT_EQ(forwarder.dropped().stopped, 2);
    ASSERT_EQ(forwarder.dropped().total(), 2);
}

/// @brief it should log and count as dropped the backlog frames that it skips because
/// their times fall inside data that the Core stores, when the Core holds no sample at
/// those times. The Core refuses an open anywhere in a stored domain as an overlap, so
/// the overlap alone does not show that the Core holds the frame.
TEST_F(ForwarderSpoolTest, CountsBacklogFramesInsideStoredDataThatTheCoreDoesNotHold) {
    const auto header = timed_header();
    {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (int i = 0; i < 4; i++)
            ASSERT_NIL(writer->write(timed(static_cast<float>(i))));
        ASSERT_NIL(writer->close());
    }
    const auto server = std::make_shared<GatedFactory>();
    // One stored domain from stamp(0) to stamp(3), with samples only at its ends.
    server->hold({0, 3}, stamp(3));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}, .time_groups = {{1}}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = fixed_header(header),
         .read_times = server->read_times()}
    );
    ASSERT_NIL(forwarder.write(timed(4)));
    // The Core holds no sample of frames 1 and 2, so they are lost, not held.
    ASSERT_AWAITED_SAME(forwarder.dropped().refused, 2);
    ASSERT_AWAITED(this->spool->segments().empty());
    ASSERT_NIL(forwarder.close());
    auto values = server->written_values();
    std::ranges::sort(values);
    ASSERT_EQ(values, (std::vector<float>{0, 3, 4}));
    ASSERT_EQ(forwarder.dropped().total(), 2);
}

/// @brief it should not skip backlog frames inside data that the Core stores as held
/// when the read of the stored samples fails once. A search by writer opens takes any
/// time inside a stored domain as held, so it cannot tell a held frame from a lost one.
TEST_F(ForwarderSpoolTest, CountsBacklogFramesInsideStoredDataAfterAFailedRead) {
    const auto header = timed_header();
    {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (int i = 0; i < 4; i++)
            ASSERT_NIL(writer->write(timed(static_cast<float>(i))));
        ASSERT_NIL(writer->close());
    }
    const auto server = std::make_shared<GatedFactory>();
    // One stored domain from stamp(0) to stamp(3), with samples only at its ends.
    server->hold({0, 3}, stamp(3));
    server->allow(1000);
    const auto stored = server->read_times();
    auto reads = std::make_shared<std::atomic<size_t>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}, .time_groups = {{1}}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = fixed_header(header),
         .read_times =
             [stored, reads](
                 const spool::ChannelBounds &bounds,
                 const std::unordered_map<std::uint32_t, x::telem::DataType> &types,
                 const std::shared_ptr<freighter::Canceler> &canceler
             ) -> std::pair<spool::StoredTimes, x::errors::Error> {
             // The first read fails, as when the Core is lost again right after
             // the open that it refused.
             if (reads->fetch_add(1) == 0) return {{}, freighter::UNREACHABLE};
             return stored(bounds, types, canceler);
         }}
    );
    ASSERT_NIL(forwarder.write(timed(4)));
    // The Core holds no sample of frames 1 and 2, so they are lost, not held.
    ASSERT_AWAITED_SAME(forwarder.dropped().refused, 2);
    ASSERT_AWAITED(this->spool->segments().empty());
    ASSERT_NIL(forwarder.close());
    auto values = server->written_values();
    std::ranges::sort(values);
    ASSERT_EQ(values, (std::vector<float>{0, 3, 4}));
    ASSERT_EQ(forwarder.dropped().total(), 2);
}

/// @brief it should keep the backlog frames inside data that the Core stores, skip
/// none, and count none as dropped while each read of the stored samples fails, and
/// leave them in the spool at a close.
TEST_F(ForwarderSpoolTest, KeepsBacklogFramesWhileEachStoredSampleReadFails) {
    const auto header = timed_header();
    {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (int i = 0; i < 4; i++)
            ASSERT_NIL(writer->write(timed(static_cast<float>(i))));
        ASSERT_NIL(writer->close());
    }
    const auto server = std::make_shared<GatedFactory>();
    // One stored domain from stamp(0) to stamp(3), with samples only at its ends.
    server->hold({0, 3}, stamp(3));
    server->allow(1000);
    auto reads = std::make_shared<std::atomic<size_t>>(0);
    {
        Forwarder forwarder(
            server,
            {.channels = {1}, .time_groups = {{1}}},
            {.drain_timeout = SHORT_DRAIN,
             .breaker = {.base_interval = x::telem::MILLISECOND},
             .spool = this->spool,
             .segment_header = fixed_header(header),
             .read_times =
                 [reads](
                     const spool::ChannelBounds &,
                     const std::unordered_map<std::uint32_t, x::telem::DataType> &,
                     const std::shared_ptr<freighter::Canceler> &
                 ) -> std::pair<spool::StoredTimes, x::errors::Error> {
                 reads->fetch_add(1);
                 return {{}, freighter::UNREACHABLE};
             }}
        );
        ASSERT_NIL(forwarder.write(timed(4)));
        ASSERT_AWAITED_AT_LEAST(reads->load(), 3);
        ASSERT_EQ(forwarder.dropped().total(), 0);
        static_cast<void>(forwarder.close());
        ASSERT_EQ(forwarder.dropped().total(), 0);
    }
    for (const auto v: server->written_values()) {
        ASSERT_NE(v, 1);
        ASSERT_NE(v, 2);
    }
    ASSERT_FALSE(this->spool->segments().empty());
}

/// @brief the channels of a backlog, and a channel on which the Core can miss the times
/// of some frames.
struct HeldShape {
    std::string name;
    /// @brief the time groups of the segment.
    std::vector<std::vector<std::uint32_t>> groups;
    /// @brief the channel that misses the times.
    std::uint32_t partial;
    /// @brief the channels that the authority filter dropped.
    std::vector<std::uint32_t> dropped;
    /// @brief the channels with no samples in the frames.
    std::vector<std::uint32_t> absent;
};

/// @brief how the Core reports the overlap of a frame that it holds.
enum class Refusal { OPEN, WRITE, COMMIT };

/// @brief a Core that keeps the times of each channel. As on the Core, it refuses a
/// writer or a frame that reaches a stored domain of one of its channels, and a frame
/// that holds a time group in part.
class TimedFactory final : public ::driver::pipeline::WriterFactory {
    using Times = std::map<std::uint32_t, std::vector<x::telem::Timestamp>>;
    using Domains = std::map<std::uint32_t, std::vector<x::telem::TimeRange>>;

    const Refusal refusal;
    /// @brief times of a channel at which the Core refuses the writers that only
    /// persist.
    struct Block {
        std::uint32_t channel;
        x::telem::TimeRange range;
        x::errors::Error err;
        bool commits_only;
    };
    std::mutex mu;
    std::condition_variable cv;
    Times times;
    /// @brief the times that writers stored on each channel, in the order of the
    /// commits.
    Times log;
    Domains domains;
    std::vector<Block> blocks;
    bool stalled = false;

    /// @returns the error of the first block that refuses a writer that only persists
    /// at the times at.
    [[nodiscard]] x::errors::Error blocked(const Times &at, const bool commits) {
        for (const auto &b: this->blocks) {
            const auto it = at.find(b.channel);
            if (it == at.end() || (b.commits_only && !commits)) continue;
            if (std::ranges::none_of(it->second, [&b](const x::telem::Timestamp t) {
                    return t >= b.range.start && t < b.range.end;
                }))
                continue;
            this->refusals++;
            return b.err;
        }
        return x::errors::NIL;
    }

    [[nodiscard]] bool
    holds(const std::uint32_t channel, const x::telem::Timestamp t) const {
        const auto it = this->domains.find(channel);
        return it != this->domains.end() &&
               std::ranges::any_of(it->second, [t](const x::telem::TimeRange &d) {
                   return t >= d.start && t < d.end;
               });
    }

    class Writer final : public ::driver::pipeline::Writer {
        TimedFactory &factory;
        const synnax::framer::WriterConfig config;
        Times pending;
        bool overlap = false;

        /// @returns the times of channel in fr.
        [[nodiscard]] const x::telem::Series *
        times_of(const x::telem::Frame &fr, const std::uint32_t channel) const {
            for (std::uint32_t g = 0; g < this->config.time_groups.size(); g++) {
                const auto &group = this->config.time_groups[g];
                if (std::ranges::find(group, channel) == group.end()) continue;
                return fr.time(g);
            }
            return nullptr;
        }

    public:
        Writer(TimedFactory &factory, synnax::framer::WriterConfig config):
            factory(factory), config(std::move(config)) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            std::unique_lock lock(this->factory.mu);
            const bool live = this->config.mode != synnax::framer::PersistOnly;
            if (live) {
                this->factory.live_writes++;
                this->factory.cv.wait(lock, [this] { return !this->factory.stalled; });
            }
            for (const auto &group: this->config.time_groups) {
                const auto in = std::ranges::count_if(group, [&fr](const auto key) {
                    return fr.contains(key);
                });
                if (in != 0 && !std::cmp_equal(in, group.size()))
                    return x::errors::Error(x::errors::VALIDATION, "a partial group");
            }
            Times added;
            for (const auto key: *fr.channels) {
                if (std::ranges::find(this->config.channels, key) ==
                    this->config.channels.end())
                    return x::errors::Error(
                        x::errors::VALIDATION,
                        "a channel not open"
                    );
                const auto *t = this->times_of(fr, key);
                if (t == nullptr) continue;
                auto &at = added[key];
                at.clear();
                for (std::size_t i = 0; i < t->size(); i++)
                    at.emplace_back(t->at<std::int64_t>(static_cast<int>(i)));
            }
            for (const auto &[channel, at]: added)
                for (const auto t: at) {
                    this->overlap = this->overlap || this->factory.holds(channel, t);
                    this->pending[channel].push_back(t);
                }
            if (this->overlap && this->factory.refusal == Refusal::WRITE)
                return x::errors::Error(x::errors::OVERLAP, "");
            // The live writer commits each write.
            return live ? this->commit_locked() : x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error
        set_authority(const ::driver::pipeline::Authorities &) override {
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error commit() override {
            std::lock_guard lock(this->factory.mu);
            return this->commit_locked();
        }

        x::errors::Error close() override { return x::errors::NIL; }

        void cancel() override {}

    private:
        x::errors::Error commit_locked() {
            if (this->overlap) return x::errors::Error(x::errors::OVERLAP, "");
            const auto added = std::exchange(this->pending, {});
            if (this->config.mode == synnax::framer::PersistOnly)
                if (const auto err = this->factory.blocked(added, true)) return err;
            for (const auto &[channel, at]: added) {
                this->factory.store_locked(channel, at);
                auto &log = this->factory.log[channel];
                log.insert(log.end(), at.begin(), at.end());
            }
            return x::errors::NIL;
        }
    };

    void store_locked(
        const std::uint32_t channel,
        const std::vector<x::telem::Timestamp> &at
    ) {
        const auto [first, last] = std::ranges::minmax(at);
        this->domains[channel].emplace_back(first, last + x::telem::TimeSpan(1));
        auto &all = this->times[channel];
        all.insert(all.end(), at.begin(), at.end());
        std::ranges::sort(all);
    }

public:
    /// @brief the opens and commits that a block refused.
    std::atomic<std::size_t> refusals = 0;
    std::atomic<std::size_t> live_writes = 0;
    std::atomic<std::size_t> live_opens = 0;
    /// @brief runs before each open of a writer that only persists.
    std::function<void()> on_open = [] {};

    explicit TimedFactory(const Refusal refusal): refusal(refusal) {}

    /// @brief stores one domain with a sample at each of at.
    void
    store(const std::uint32_t channel, const std::vector<x::telem::Timestamp> &at) {
        std::lock_guard lock(this->mu);
        this->store_locked(channel, at);
    }

    /// @brief refuses with err each writer that only persists and reaches range on
    /// channel, until unblock. The first block that applies gives the error.
    /// @param commits_only true to let such a writer open.
    void block(
        const std::uint32_t channel,
        const x::telem::TimeRange range,
        const x::errors::Error &err,
        const bool commits_only = false
    ) {
        std::lock_guard lock(this->mu);
        this->blocks.push_back({channel, range, err, commits_only});
    }

    void unblock() {
        std::lock_guard lock(this->mu);
        this->blocks.clear();
    }

    /// @brief makes each live write wait while value is true.
    void stall(const bool value) {
        {
            std::lock_guard lock(this->mu);
            this->stalled = value;
        }
        this->cv.notify_all();
    }

    /// @returns the times that writers stored on channel, in the order of the commits.
    std::vector<x::telem::Timestamp> taken(const std::uint32_t channel) {
        std::lock_guard lock(this->mu);
        return this->log[channel];
    }

    /// @returns each stored time of channel in order, twice when it is stored twice.
    std::vector<x::telem::Timestamp> stored(const std::uint32_t channel) {
        std::lock_guard lock(this->mu);
        return this->times[channel];
    }

    ReadTimes read_times() {
        return [this](
                   const spool::ChannelBounds &bounds,
                   const std::unordered_map<std::uint32_t, x::telem::DataType> &,
                   const std::shared_ptr<freighter::Canceler> &
               ) {
            spool::StoredTimes stored;
            for (const auto &[channel, range]: bounds) {
                auto &at = stored[channel];
                at = this->stored(channel);
                std::erase_if(at, [&range](const x::telem::Timestamp t) {
                    return t < range.start || t >= range.end;
                });
            }
            return std::pair{stored, x::errors::NIL};
        };
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        if (config.mode == synnax::framer::PersistOnly)
            this->on_open();
        else
            this->live_opens++;
        std::lock_guard lock(this->mu);
        for (const auto &[key, type]: config.data_types)
            if (std::ranges::find(config.channels, key) == config.channels.end())
                return {
                    nullptr,
                    x::errors::Error(x::errors::VALIDATION, "a type of no channel")
                };
        for (const auto &[key, unit]: config.units)
            if (std::ranges::find(config.channels, key) == config.channels.end())
                return {
                    nullptr,
                    x::errors::Error(x::errors::VALIDATION, "a unit of no channel")
                };
        if (this->refusal == Refusal::OPEN &&
            std::ranges::any_of(config.channels, [&](const auto key) {
                return this->holds(key, config.start);
            }))
            return {nullptr, x::errors::Error(x::errors::OVERLAP, "")};
        if (config.mode == synnax::framer::PersistOnly) {
            Times at;
            for (const auto key: config.channels)
                at[key] = {config.start};
            if (const auto err = this->blocked(at, false)) return {nullptr, err};
        }
        return {std::make_unique<Writer>(*this, config), x::errors::NIL};
    }
};

/// @brief a backlog of frames at the times 10, 20, 30, and 40 on three time groups of
/// one channel. The Core holds all of them on channel 1, and none on
/// channels 2 and 3.
class ForwarderMissingTest : public ForwarderSpoolTest {
protected:
    using Times = std::vector<x::telem::Timestamp>;

    const std::shared_ptr<TimedFactory> server = std::make_shared<TimedFactory>(
        Refusal::OPEN
    );
    const std::shared_ptr<TestClock> clock = std::make_shared<TestClock>();
    const std::shared_ptr<Warnings> warnings = std::make_shared<Warnings>();
    /// @brief runs before each read of stored samples.
    std::function<void()> on_read = [] {};
    /// @brief the reads of stored samples that fail before one succeeds.
    std::atomic<int> failed_reads = 0;
    /// @brief reads the stored range of a refused group.
    ReadStored read_stored;

    static Times at(const std::vector<std::int64_t> &times) {
        return {times.begin(), times.end()};
    }

    static x::telem::TimeRange only(const std::int64_t t) {
        return {x::telem::Timestamp(t), x::telem::Timestamp(t + 1)};
    }

    static x::telem::TimeRange always() {
        return {x::telem::Timestamp(0), x::telem::TIMESTAMP_MAX};
    }

    static x::telem::Frame frame_at(const std::int64_t t) {
        x::telem::Frame fr;
        for (std::uint32_t g = 0; g < 3; g++) {
            fr.emplace(g + 1, x::telem::Series(static_cast<float>(t)));
            fr.emplace_time(g, x::telem::Series(std::vector{x::telem::Timestamp(t)}));
        }
        return fr;
    }

    /// @returns a frame with a sample at each of times on each time group.
    static x::telem::Frame frame_of(const Times &times) {
        x::telem::Frame fr;
        for (std::uint32_t g = 0; g < 3; g++) {
            fr.emplace(g + 1, x::telem::Series(std::vector<float>(times.size())));
            fr.emplace_time(g, x::telem::Series(times));
        }
        return fr;
    }

    /// @brief stores in one segment of the spool a frame for each of frames, with those
    /// times on each time group, or with a sample on channel 1 and no times for none.
    [[nodiscard]] spool::Header spool_frames(const std::vector<Times> &frames) const {
        auto header = three_groups();
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (const auto &times: frames)
            EXPECT_NIL(writer->write(
                times.empty() ? x::telem::Frame(1, x::telem::Series(1.0f))
                              : frame_of(times)
            ));
        EXPECT_NIL(writer->close());
        return header;
    }

    /// @brief makes the Core refuse each commit on channel as not valid, for one stored
    /// range that holds every time.
    void refuse_group(const std::uint32_t channel) {
        this->read_stored = [](const std::vector<std::uint32_t> &,
                               x::telem::Timestamp,
                               const std::shared_ptr<freighter::Canceler> &) {
            return std::pair{std::optional{always()}, x::errors::NIL};
        };
        this->server->block(channel, always(), x::errors::VALIDATION, true);
    }

    /// @brief makes another writer store times on channel once the Core refused a
    /// batch and then its first frame, which splits the frame.
    void store_after_split(const std::uint32_t channel, const Times &times) const {
        this->server->on_open =
            [server = this->server.get(), channel, times, done = false]() mutable {
                if (server->refusals < 2 || std::exchange(done, true)) return;
                server->store(channel, times);
            };
    }

    static spool::Header three_groups() {
        auto header = task_header();
        header.channels = {1, 2, 3};
        header.data_types.assign(3, x::telem::FLOAT32_T);
        header.time_groups = {{1}, {2}, {3}};
        return header;
    }

    /// @brief stores the backlog in the spool, and channel 1 of it on the Core.
    [[nodiscard]] spool::Header spool_backlog() {
        this->server->store(1, at({10, 20, 30, 40}));
        auto header = three_groups();
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (const auto t: {10, 20, 30, 40})
            EXPECT_NIL(writer->write(frame_at(t)));
        EXPECT_NIL(writer->close());
        return header;
    }

    /// @brief stores in the spool a backlog that the Core does not hold, and damages
    /// the frame at 20 at the first open of a writer that only persists.
    /// @returns the header and the path of the segment.
    [[nodiscard]] std::pair<spool::Header, std::filesystem::path> spool_damaged() {
        auto header = three_groups();
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (const auto t: {10, 20, 30, 40})
            EXPECT_NIL(writer->write(frame_at(t)));
        EXPECT_NIL(writer->close());
        const auto key = this->spool->segments().front();
        const auto path = this->dir / (std::to_string(key) + ".seg");
        this->server->on_open = [path, done = false]() mutable {
            if (!std::exchange(done, true)) damage(path);
        };
        return {header, path};
    }

    /// @brief damages the middle of the segment at path, which is before its last
    /// frame, so the segment still opens.
    static void damage(const std::filesystem::path &path) {
        const auto middle = std::filesystem::file_size(path) / 2;
        std::fstream file(path, std::ios::in | std::ios::out | std::ios::binary);
        file.seekp(static_cast<std::streamoff>(middle));
        file.write("bad!", 4);
    }

    [[nodiscard]] std::unique_ptr<Forwarder>
    open(const spool::Header &header, const std::shared_ptr<Budget> &budget = nullptr) {
        ForwarderConfig config{
            .drop_report_interval = x::telem::HOUR,
            .held_wait = x::telem::MINUTE,
            .warn = record(this->warnings),
            .breaker = {.base_interval = x::telem::MILLISECOND},
            .spool = this->spool,
            .segment_header = fixed_header(header),
            .read_stored = this->read_stored,
            .read_times =
                [this, read = this->server->read_times()](
                    const spool::ChannelBounds &bounds,
                    const std::unordered_map<std::uint32_t, x::telem::DataType> &types,
                    const std::shared_ptr<freighter::Canceler> &canceler
                ) -> std::pair<spool::StoredTimes, x::errors::Error> {
                this->on_read();
                if (this->failed_reads.fetch_sub(1) > 0)
                    return {{}, freighter::UNREACHABLE};
                return read(bounds, types, canceler);
            },
            .clock = [clock = this->clock] { return clock->now(); },
        };
        if (budget != nullptr) config.budget = budget;
        const synnax::channel::Unit psi{.key = 1, .text = "psi"};
        return std::make_unique<Forwarder>(
            this->server,
            synnax::framer::WriterConfig{
                .channels = header.channels,
                .time_groups = header.time_groups,
                .data_types =
                    {{1, header.data_types[0]},
                     {2, header.data_types[1]},
                     {3, header.data_types[2]}},
                .units = {{1, psi}, {2, psi}, {3, psi}},
            },
            std::move(config)
        );
    }

    /// @returns success once the forwarder removed the segment that it sent.
    [[nodiscard]] ::testing::AssertionResult drained() const {
        return this->awaited(
            [this] { return this->spool->order().empty(); },
            "an empty spool"
        );
    }

    [[nodiscard]] ::testing::AssertionResult waits_for_hold() const {
        return this->awaited(
            [this] { return waits_for_writer(this->warnings); },
            "waits_for_writer(warnings)"
        );
    }
};

/// @brief it should send the missing samples up to an earlier frame of another
/// forwarder, show that it waits, and send the rest after that frame.
TEST_F(ForwarderMissingTest, WaitsForTheTurnOfAnotherForwarder) {
    const auto header = this->spool_backlog();
    auto &order = this->spool->order();
    const auto other = order.owner();
    order.mark_segment(1000, other, 2, x::telem::Timestamp(25));
    order.set_waiting(other, x::telem::Timestamp(25));
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->awaited(
        [&] { return warned(*this->warnings, "Waiting for frames from another task"); },
        "the wait on the task status"
    ));
    const auto checks = order.checks();
    ASSERT_AWAITED_AT_LEAST(order.checks(), checks + 3);
    ASSERT_EQ(this->server->taken(2), at({10, 20}));
    ASSERT_EQ(this->server->taken(3), at({10, 20}));
    this->server->store(2, at({25}));
    order.set_done(other);
    order.remove_segment(1000);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), Times{});
    ASSERT_EQ(this->server->taken(2), at({10, 20, 30, 40}));
    ASSERT_EQ(this->server->taken(3), at({10, 20, 30, 40}));
    ASSERT_EQ(this->server->stored(2), at({10, 20, 25, 30, 40}));
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should wait while another writer holds the times of one missing group, and
/// send each missing group once in order after the hold ends.
TEST_F(ForwarderMissingTest, WaitsForAHoldOfAnotherWriter) {
    const auto header = this->spool_backlog();
    this->server->block(3, always(), x::errors::HELD);
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->waits_for_hold());
    const auto refusals = this->server->refusals.load();
    ASSERT_AWAITED_AT_LEAST(this->server->refusals.load(), refusals + 2);
    ASSERT_EQ(forwarder->dropped().total(), 0);
    ASSERT_EQ(this->server->taken(3), Times{});
    this->server->unblock();
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), Times{});
    ASSERT_EQ(this->server->taken(2), at({10, 20, 30, 40}));
    ASSERT_EQ(this->server->taken(3), at({10, 20, 30, 40}));
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should drop only the held group of the held frames once the hold outlasts
/// held_wait, count each of those frames once, and send the other missing samples.
TEST_F(ForwarderMissingTest, DropsOnlyTheSamplesOfAHoldThatOutlastsTheWait) {
    const auto header = this->spool_backlog();
    this->server->block(
        2,
        {x::telem::Timestamp(20), x::telem::Timestamp(31)},
        x::errors::HELD_WRITE
    );
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->waits_for_hold());
    this->clock->advance(std::chrono::minutes(2));
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), Times{});
    ASSERT_EQ(this->server->taken(2), at({10, 40}));
    ASSERT_EQ(this->server->taken(3), at({10, 20, 30, 40}));
    ASSERT_EQ(forwarder->dropped().uncontrolled, 2);
    ASSERT_EQ(forwarder->dropped().total(), 2);
}

/// @brief it should wait held_wait again for a later hold of the same backlog, once it
/// sent missing samples past an earlier hold that outlasted held_wait.
TEST_F(ForwarderMissingTest, WaitsAgainForALaterHoldOfTheBacklog) {
    const auto header = this->spool_backlog();
    this->server->block(2, only(10), x::errors::HELD);
    this->server->block(2, only(30), x::errors::HELD);
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->waits_for_hold());
    this->clock->advance(std::chrono::minutes(2));
    ASSERT_AWAITED_SAME(this->server->taken(3).size(), 2);
    const auto refusals = this->server->refusals.load();
    ASSERT_AWAITED_AT_LEAST(this->server->refusals.load(), refusals + 2);
    ASSERT_EQ(forwarder->dropped().uncontrolled, 1);
    this->server->unblock();
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(2), at({20, 30, 40}));
    ASSERT_EQ(this->server->taken(3), at({10, 20, 30, 40}));
    ASSERT_EQ(forwarder->dropped().total(), 1);
}

/// @brief a group of a split frame that the Core holds in part, and one that it
/// refuses.
struct SplitCase {
    std::string name;
    std::uint32_t partial;
    std::uint32_t refused;
    /// @brief the reads of stored samples that fail.
    int failed_reads = 0;
};

class ForwarderSplitTest : public ForwarderMissingTest,
                           public ::testing::WithParamInterface<SplitCase> {
protected:
    /// @brief checks that the Core has each sample of times once, without the refused
    /// group, and that the forwarder sent only the ones at sent of the partial group.
    void expect_stored(const Times &times, const Times &sent) const {
        const auto &p = GetParam();
        for (const std::uint32_t channel: {1, 2, 3}) {
            const auto refused = channel == p.refused;
            EXPECT_EQ(this->server->stored(channel), refused ? Times{} : times);
            if (channel == p.partial) { EXPECT_EQ(this->server->taken(channel), sent); }
        }
    }
};

/// @brief it should send the samples that the Core lacks of a time group that the Core
/// holds in part, when it sends the frame one group at a time, send the other groups
/// once, and count only the group that the Core refused.
TEST_P(ForwarderSplitTest, SendsTheMissingSamplesOfAGroup) {
    const auto times = at({10, 11, 12, 13});
    const auto header = this->spool_frames({times});
    this->failed_reads = GetParam().failed_reads;
    this->server->block(GetParam().refused, always(), x::errors::VALIDATION, true);
    this->store_after_split(GetParam().partial, at({12, 13}));
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    this->expect_stored(times, at({10, 11}));
    ASSERT_EQ(forwarder->dropped().refused, 1);
    ASSERT_EQ(forwarder->dropped().total(), 1);
}

/// @brief it should lose no group of a split frame when an earlier writer also sent a
/// frame with no times after it.
TEST_P(ForwarderSplitTest, SendsEachGroupBeforeAFrameWithNoTimes) {
    const auto times = at({10, 11, 12, 13});
    const auto header = this->spool_frames({times, {}});
    this->failed_reads = GetParam().failed_reads;
    this->server->block(GetParam().refused, always(), x::errors::VALIDATION, true);
    this->store_after_split(GetParam().partial, at({12, 13}));
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    this->expect_stored(times, at({10, 11}));
    ASSERT_EQ(forwarder->dropped().refused, 1);
    ASSERT_EQ(forwarder->dropped().total(), 1);
}

/// @brief it should ask the Core once to refuse a group of a split frame, and leave the
/// group out of the later frames in the same stored range, and count each of them.
TEST_P(ForwarderSplitTest, LeavesARefusedGroupOutOfTheLaterFrames) {
    std::vector<Times> frames;
    Times times;
    for (std::int64_t t = 10; t < 110; t += 10) {
        frames.push_back(at({t, t + 1}));
        times.insert(times.end(), frames.back().begin(), frames.back().end());
    }
    const auto header = this->spool_frames(frames);
    this->failed_reads = GetParam().failed_reads;
    this->refuse_group(GetParam().refused);
    this->store_after_split(GetParam().partial, at({11}));
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    Times sent = times;
    std::erase(sent, x::telem::Timestamp(11));
    this->expect_stored(times, sent);
    // The batch, its first frame, and the group alone.
    ASSERT_EQ(this->server->refusals.load(), 3);
    ASSERT_EQ(forwarder->dropped().refused, frames.size());
    ASSERT_EQ(forwarder->dropped().total(), frames.size());
}

INSTANTIATE_TEST_SUITE_P(
    Groups,
    ForwarderSplitTest,
    ::testing::Values(
        SplitCase{.name = "FirstThenRefused", .partial = 1, .refused = 2},
        SplitCase{.name = "FirstThenLastRefused", .partial = 1, .refused = 3},
        SplitCase{.name = "MiddleAfterRefused", .partial = 2, .refused = 1},
        SplitCase{.name = "MiddleThenRefused", .partial = 2, .refused = 3},
        SplitCase{.name = "LastAfterRefused", .partial = 3, .refused = 1},
        SplitCase{
            .name = "FirstWithFailedReads",
            .partial = 1,
            .refused = 3,
            .failed_reads = 2,
        },
        SplitCase{
            .name = "LastWithFailedReads",
            .partial = 3,
            .refused = 1,
            .failed_reads = 2,
        }
    ),
    [](const ::testing::TestParamInfo<SplitCase> &info) { return info.param.name; }
);

/// @brief it should count a refused group of a later frame that the Core holds in part,
/// when it leaves the group out of the missing samples of that frame.
TEST_F(ForwarderMissingTest, CountsARefusedGroupOfALaterFrameThatTheCoreHoldsInPart) {
    const auto header = this->spool_frames({at({10}), at({20}), at({30})});
    this->server->store(2, at({20}));
    this->server->store(2, at({30}));
    this->refuse_group(3);
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->stored(1), at({10, 20, 30}));
    ASSERT_EQ(this->server->stored(2), at({10, 20, 30}));
    ASSERT_EQ(this->server->taken(3), Times{});
    ASSERT_EQ(forwarder->dropped().refused, 3);
    ASSERT_EQ(forwarder->dropped().total(), 3);
}

/// @brief it should count a refused group of a frame once while a hold of another group
/// makes the frame go again.
TEST_F(ForwarderMissingTest, CountsARefusedGroupOnceWhileTheFrameGoesAgain) {
    const auto header = this->spool_frames({at({10}), at({20}), at({30})});
    this->refuse_group(3);
    this->server->block(1, only(20), x::errors::HELD, true);
    const auto forwarder = this->open(header);
    // The batch, its first frame, and the group alone, and then the hold.
    ASSERT_AWAITED_AT_LEAST(this->server->refusals.load(), 6);
    ASSERT_EQ(forwarder->dropped().refused, 3);
    this->server->unblock();
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), at({10, 20, 30}));
    ASSERT_EQ(this->server->taken(2), at({10, 20, 30}));
    ASSERT_EQ(this->server->taken(3), Times{});
    ASSERT_EQ(forwarder->dropped().total(), 3);
}

/// @brief it should count a refused group of a frame once when the missing samples of
/// the frame wait for a hold and go again.
TEST_F(ForwarderMissingTest, CountsARefusedGroupOnceWhileTheMissingSamplesGoAgain) {
    const auto header = this->spool_frames({at({10}), at({20}), at({30})});
    this->server->store(2, at({20}));
    this->refuse_group(3);
    this->server->block(1, only(20), x::errors::HELD);
    const auto forwarder = this->open(header);
    // The batch, its first frame, and the group alone, and then the hold.
    ASSERT_AWAITED_AT_LEAST(this->server->refusals.load(), 6);
    this->server->unblock();
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), at({10, 20, 30}));
    ASSERT_EQ(this->server->taken(2), at({10, 30}));
    ASSERT_EQ(this->server->taken(3), Times{});
    ASSERT_EQ(forwarder->dropped().refused, 3);
    ASSERT_EQ(forwarder->dropped().total(), 3);
}

/// @brief it should send the missing samples of the frames before and after a frame
/// with no times.
TEST_F(ForwarderMissingTest, SendsTheMissingSamplesAroundAFrameWithNoTimes) {
    this->server->store(1, at({10, 20}));
    const auto header = this->spool_frames({at({10}), {}, at({20})});
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), Times{});
    ASSERT_EQ(this->server->taken(2), at({10, 20}));
    ASSERT_EQ(this->server->taken(3), at({10, 20}));
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should send each missing sample once when the connection to the Core fails
/// after it stored only some of the missing groups.
TEST_F(ForwarderMissingTest, SendsNoSampleTwiceAfterALostConnection) {
    const auto header = this->spool_backlog();
    this->server->block(3, always(), freighter::UNREACHABLE);
    const auto forwarder = this->open(header);
    ASSERT_AWAITED_AT_LEAST(this->server->refusals.load(), 3);
    ASSERT_EQ(this->server->taken(2), at({10, 20, 30, 40}));
    ASSERT_EQ(this->server->taken(3), Times{});
    this->server->unblock();
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), Times{});
    ASSERT_EQ(this->server->taken(2), at({10, 20, 30, 40}));
    ASSERT_EQ(this->server->taken(3), at({10, 20, 30, 40}));
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should keep the missing samples while the disk of the Core is full, with
/// the live writer open, and send each one once the disk has room.
TEST_F(ForwarderMissingTest, KeepsTheMissingSamplesWhileTheDiskOfTheCoreIsFull) {
    const auto header = this->spool_backlog();
    this->server->block(3, always(), synnax::errors::DISK_FULL);
    const auto forwarder = this->open(header);
    ASSERT_AWAITED_AT_LEAST(this->server->refusals.load(), 3);
    ASSERT_EQ(this->server->taken(2), at({10, 20, 30, 40}));
    ASSERT_EQ(this->server->taken(3), Times{});
    this->server->unblock();
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), Times{});
    ASSERT_EQ(this->server->taken(2), at({10, 20, 30, 40}));
    ASSERT_EQ(this->server->taken(3), at({10, 20, 30, 40}));
    ASSERT_EQ(this->server->live_opens.load(), 1);
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should send the missing samples of large frames in parts, move the read
/// offset only past the frames of each part, and send the rest later.
TEST_F(ForwarderMissingTest, SendsTheMissingSamplesOfLargeFramesInParts) {
    const Times times = at({10, 20, 30, 40});
    this->server->store(1, times);
    auto header = three_groups();
    header.data_types[0] = x::telem::STRING_T;
    // Two of these frames are more than one part.
    const std::string large(std::size_t{5} * 1024 * 1024 / 2, 'a');
    const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
    for (const auto t: times) {
        x::telem::Frame fr;
        fr.emplace(1, x::telem::Series(large));
        for (std::uint32_t g = 0; g < 3; g++) {
            if (g > 0) fr.emplace(g + 1, x::telem::Series(1.0f));
            fr.emplace_time(g, x::telem::Series(std::vector{t}));
        }
        ASSERT_NIL(writer->write(fr));
    }
    ASSERT_NIL(writer->close());
    ASSERT_EQ(this->spool->segments().size(), 1);
    const auto key = this->spool->segments().front();
    this->server->block(2, only(30), x::errors::HELD);
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->waits_for_hold());
    ASSERT_EQ(this->server->taken(2), at({10, 20}));
    ASSERT_EQ(this->server->taken(3), at({10, 20}));
    {
        const auto reader = ASSERT_NIL_P(this->spool->open_reader(key));
        auto next = ASSERT_NIL_P(reader->read());
        ASSERT_EQ(
            std::move(next).value_or(frame_at(0)).time(0)->at<std::int64_t>(0),
            30
        );
    }
    this->server->unblock();
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(2), times);
    ASSERT_EQ(this->server->taken(3), times);
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should go on after another writer holds the times of a missing group of
/// frames that the live writer sends from a spill, and send them once the hold ends.
TEST_F(ForwarderMissingTest, WaitsForAHoldOfASpillOfTheLiveWriter) {
    constexpr int frames = 30;
    std::vector<std::int64_t> all;
    all.reserve(frames);
    for (std::int64_t i = 1; i <= frames; i++)
        all.push_back(10 * i);
    // The queue holds fewer frames than this, so the Core holds only spilled ones.
    this->server->store(1, at({all.begin() + 10, all.end()}));
    this->server->block(2, always(), x::errors::HELD);
    this->server->stall(true);
    x::defer::defer release([this] { this->server->stall(false); });
    const auto forwarder = this->open(
        three_groups(),
        std::make_shared<Budget>(8 * FRAME_SIZE)
    );
    ASSERT_NIL(forwarder->write(frame_at(all.front())));
    ASSERT_AWAITED_SAME(this->server->live_writes.load(), 1);
    // A write waits for a Core that is not stalled yet, by a clock that stands still.
    this->clock->advance(std::chrono::seconds(1));
    for (int i = 1; i < frames; i++)
        ASSERT_NIL(forwarder->write(frame_at(all.at(i))));
    this->server->stall(false);
    ASSERT_TRUE(this->waits_for_hold());
    ASSERT_EQ(forwarder->dropped().total(), 0);
    this->server->unblock();
    ASSERT_AWAITED_SAME(this->server->taken(2).size(), frames);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->stored(1), at(all));
    ASSERT_EQ(this->server->taken(2), at(all));
    ASSERT_EQ(this->server->taken(3), at(all));
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should count as uncontrolled each frame with a missing group that the task
/// does not control, count a frame that the Core also refuses only as refused, and send
/// the groups that it controls.
TEST_F(ForwarderMissingTest, CountsTheMissingSamplesThatItDoesNotControl) {
    const auto header = this->spool_backlog();
    this->server->block(2, always(), x::errors::UNAUTHORIZED);
    // The Core stores other data over the second frame on channel 3.
    this->server->store(3, at({15, 25}));
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), Times{});
    ASSERT_EQ(this->server->taken(2), Times{});
    ASSERT_EQ(this->server->taken(3), at({10, 30, 40}));
    ASSERT_EQ(forwarder->dropped().uncontrolled, 3);
    ASSERT_EQ(forwarder->dropped().refused, 1);
    ASSERT_EQ(forwarder->dropped().total(), 4);
}

/// @brief it should count once a group that the task does not control when the Core
/// refuses a frame, takes one group of it, and refuses another.
TEST_F(ForwarderMissingTest, CountsOnceAGroupOfASplitFrameThatItDoesNotControl) {
    const auto header = three_groups();
    const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
    ASSERT_NIL(writer->write(frame_at(10)));
    ASSERT_NIL(writer->close());
    this->server->block(3, always(), x::errors::VALIDATION, true);
    this->server->block(1, always(), x::errors::UNAUTHORIZED, true);
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(this->server->taken(1), Times{});
    ASSERT_EQ(this->server->taken(2), at({10}));
    ASSERT_EQ(this->server->taken(3), Times{});
    ASSERT_EQ(forwarder->dropped().uncontrolled, 1);
    ASSERT_EQ(forwarder->dropped().refused, 1);
    ASSERT_EQ(forwarder->dropped().total(), 2);
}

/// @brief it should send the missing samples before a frame that starts to fail its
/// checks during the replay, and then set the segment aside.
TEST_F(ForwarderMissingTest, SetsAsideASegmentThatItCannotReadAgain) {
    const auto header = this->spool_backlog();
    const auto key = this->spool->segments().front();
    const auto path = this->dir / (std::to_string(key) + ".seg");
    this->on_read = [path, done = false]() mutable {
        if (!std::exchange(done, true)) damage(path);
    };
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_TRUE(std::filesystem::exists(path.string() + ".bad"));
    ASSERT_EQ(this->server->taken(1), Times{});
    ASSERT_EQ(this->server->taken(2), at({10}));
    ASSERT_EQ(this->server->taken(3), at({10}));
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should commit the frames that it sent before a frame that fails its
/// checks, before it sets the segment aside.
TEST_F(ForwarderMissingTest, CommitsTheFramesBeforeAFrameThatItCannotRead) {
    const auto [header, path] = this->spool_damaged();
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_TRUE(std::filesystem::exists(path.string() + ".bad"));
    for (const std::uint32_t channel: {1, 2, 3})
        ASSERT_EQ(this->server->taken(channel), at({10}));
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should keep a segment with a frame that fails its checks while the Core
/// refuses the frames before it, and send them once the Core takes them.
TEST_F(ForwarderMissingTest, KeepsTheFramesBeforeAFrameThatItCannotReadInAHold) {
    const auto [header, path] = this->spool_damaged();
    this->server->block(2, always(), x::errors::HELD, true);
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->waits_for_hold());
    ASSERT_FALSE(std::filesystem::exists(path.string() + ".bad"));
    ASSERT_EQ(this->server->taken(1), Times{});
    this->server->unblock();
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_TRUE(std::filesystem::exists(path.string() + ".bad"));
    for (const std::uint32_t channel: {1, 2, 3})
        ASSERT_EQ(this->server->taken(channel), at({10}));
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should keep a segment whose first frame starts to fail its checks before
/// the search for stored samples, and set it aside without a write.
TEST_F(ForwarderMissingTest, SetsAsideASegmentWithAFirstFrameThatItCannotReadAgain) {
    const auto header = this->spool_backlog();
    const auto key = this->spool->segments().front();
    const auto path = this->dir / (std::to_string(key) + ".seg");
    const auto first = ASSERT_NIL_P(this->spool->open_reader(key))->offset();
    this->server->on_open = [path, first, done = false]() mutable {
        if (std::exchange(done, true)) return;
        std::fstream file(path, std::ios::in | std::ios::out | std::ios::binary);
        file.seekp(static_cast<std::streamoff>(first));
        file.write("bad!", 4);
    };
    const auto forwarder = this->open(header);
    ASSERT_TRUE(this->drained());
    ASSERT_NIL(forwarder->close());
    ASSERT_TRUE(std::filesystem::exists(path.string() + ".bad"));
    ASSERT_EQ(this->server->taken(2), Times{});
    ASSERT_EQ(this->server->taken(3), Times{});
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

class ForwarderHeldTest
    : public ForwarderSpoolTest,
      public ::testing::WithParamInterface<std::tuple<HeldShape, Refusal>> {
protected:
    /// @brief the times that the Core must hold on each channel after the replay, and
    /// those that it holds.
    std::map<std::uint32_t, std::vector<x::telem::Timestamp>> expected;
    std::map<std::uint32_t, std::vector<x::telem::Timestamp>> stored;

    /// @brief replays a backlog of four frames of the shape over a Core that holds
    /// each of them, but holds only frames 0 and 3 on missing.
    /// @param covered true when one stored domain of missing goes from frame 0 to
    /// frame 3, so the Core takes nothing between them.
    /// @returns the frames that the forwarder dropped.
    Drops replay(const std::uint32_t missing, const bool covered = false) {
        const auto &[shape, refusal] = GetParam();
        const auto in = [](const std::vector<std::uint32_t> &keys,
                           const std::uint32_t key) {
            return std::ranges::find(keys, key) != keys.end();
        };
        auto header = task_header();
        header.channels.clear();
        header.data_types.clear();
        header.time_groups = shape.groups;
        for (const auto &group: shape.groups)
            for (const auto key: group) {
                header.channels.push_back(key);
                header.data_types.push_back(x::telem::FLOAT32_T);
            }
        auto gone = shape.dropped;
        gone.insert(gone.end(), shape.absent.begin(), shape.absent.end());
        // Each group has its own times.
        const auto time = [](const int value, const std::size_t group) {
            return stamp(static_cast<float>(value)) +
                   x::telem::TimeSpan(static_cast<std::int64_t>(group) * 100);
        };
        const auto frame_at = [&](const int value,
                                  const std::vector<std::uint32_t> &without) {
            x::telem::Frame fr;
            for (std::size_t g = 0; g < shape.groups.size(); g++) {
                bool present = false;
                for (const auto key: shape.groups[g]) {
                    if (in(without, key)) continue;
                    fr.emplace(key, x::telem::Series(static_cast<float>(value)));
                    present = true;
                }
                if (present)
                    fr.emplace_time(
                        static_cast<std::uint32_t>(g),
                        x::telem::Series(std::vector{time(value, g)})
                    );
            }
            return fr;
        };
        const auto server = std::make_shared<TimedFactory>(refusal);
        for (std::size_t g = 0; g < shape.groups.size(); g++)
            for (const auto key: shape.groups[g]) {
                if (in(gone, key)) continue;
                auto &all = this->expected[key];
                for (int i = 0; i < 5; i++)
                    if (key != missing || !covered || (i != 1 && i != 2))
                        all.push_back(time(i, g));
                if (key != missing)
                    server->store(
                        key,
                        {time(0, g), time(1, g), time(2, g), time(3, g)}
                    );
                else if (covered)
                    server->store(key, {time(0, g), time(3, g)});
                else {
                    server->store(key, {time(0, g)});
                    server->store(key, {time(3, g)});
                }
            }
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (int i = 0; i < 4; i++)
            EXPECT_NIL(writer->write(frame_at(i, gone), shape.dropped));
        EXPECT_NIL(writer->close());
        Forwarder forwarder(
            server,
            {.channels = header.channels, .time_groups = shape.groups},
            {.breaker = {.base_interval = x::telem::MILLISECOND},
             .spool = this->spool,
             .segment_header = fixed_header(header),
             .read_times = server->read_times()}
        );
        EXPECT_NIL(forwarder.write(frame_at(4, shape.absent)));
        EXPECT_TRUE(this->awaited(
            [&] { return this->spool->order().empty(); },
            "an empty spool"
        ));
        EXPECT_NIL(forwarder.close());
        for (const auto &[channel, times]: this->expected)
            this->stored[channel] = server->stored(channel);
        return forwarder.dropped();
    }
};

/// @brief it should skip the backlog frames that the Core holds, and count none as
/// refused.
TEST_P(ForwarderHeldTest, SkipsFramesThatTheCoreHolds) {
    const auto dropped = this->replay(0);
    ASSERT_EQ(this->stored, this->expected);
    ASSERT_EQ(dropped.refused, 0);
    ASSERT_EQ(dropped.total(), 0);
}

/// @brief it should store once the samples of the backlog frames that the Core misses
/// on one channel, and count no drop.
TEST_P(ForwarderHeldTest, SendsTheSamplesThatTheCoreMissesOfFramesThatItHoldsInPart) {
    const auto &shape = std::get<0>(GetParam());
    const auto dropped = this->replay(shape.partial);
    ASSERT_EQ(this->stored, this->expected);
    ASSERT_EQ(dropped.refused, 0);
    ASSERT_EQ(dropped.total(), 0);
}

/// @brief it should count as refused the backlog frames whose samples the Core misses
/// on one channel, when it stores other data there.
TEST_P(ForwarderHeldTest, CountsFramesThatTheCoreHoldsInPart) {
    const auto &shape = std::get<0>(GetParam());
    const auto dropped = this->replay(shape.partial, true);
    ASSERT_EQ(this->stored, this->expected);
    ASSERT_EQ(dropped.refused, 2);
    ASSERT_EQ(dropped.total(), 2);
}

/// @returns the shapes that the replay checks.
std::vector<HeldShape> held_shapes() {
    return {
        HeldShape{"FirstOfAGroup", {{1, 2}}, 1},
        HeldShape{"LastOfAGroup", {{1, 2}}, 2},
        HeldShape{"TwoGroups", {{1}, {2}}, 2},
        HeldShape{"DroppedFirstGroup", {{2}, {1}, {3}}, 3, {2}},
        HeldShape{"DroppedMiddleGroup", {{1}, {2}, {3}}, 3, {2}},
        HeldShape{"DroppedLastGroup", {{1}, {3}, {2}}, 3, {2}},
        HeldShape{"PartlyDroppedGroup", {{2, 1}, {3}}, 1, {2}},
        HeldShape{"GroupWithNoSamples", {{2}, {1}, {3}}, 3, {}, {2}},
    };
}

INSTANTIATE_TEST_SUITE_P(
    Shapes,
    ForwarderHeldTest,
    ::testing::Combine(
        ::testing::ValuesIn(held_shapes()),
        ::testing::Values(Refusal::OPEN, Refusal::WRITE, Refusal::COMMIT)
    ),
    [](const auto &info) {
        const auto &shape = std::get<0>(info.param);
        const auto refusal = std::get<1>(info.param);
        if (refusal == Refusal::OPEN) return shape.name + "AtOpen";
        return shape.name + (refusal == Refusal::WRITE ? "AtWrite" : "AtCommit");
    }
);

/// @brief it should open the live writer with no start when the Core holds the end of
/// the backlog, such as the frames of a live writer from before a restart, so the open
/// does not overlap.
TEST_F(ForwarderSpoolTest, OpensWithNoStartWhenTheCoreHoldsTheEndOfTheBacklog) {
    const auto header = task_header();
    write_segment(*this->spool, header, 4);
    const auto server = std::make_shared<GatedFactory>();
    server->hold_range(stamp(3), stamp(9));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(10)));
    ASSERT_AWAITED_SAME(server->written_values().size(), 5);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1, 2, 3}));
    ASSERT_EQ(server->starts(), std::vector{x::telem::Timestamp(0)});
    ASSERT_EQ(server->overlapped_opens.load(), 0);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should go on when the Core holds every frame of the first segment that
/// its task left before a restart and the first frame of the next one.
TEST_F(ForwarderSpoolTest, GoesOnPastASegmentThatTheCoreHoldsAll) {
    this->reopen({.segment_bytes = 1});
    const auto header = task_header();
    write_segment(*this->spool, header, 4);
    const auto server = std::make_shared<GatedFactory>();
    server->hold({0, 1}, stamp(1));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(4)));
    ASSERT_AWAITED_SAME(server->written_values().size(), 5);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{2, 3}));
    ASSERT_LE(server->overlapped_opens.load(), 4);
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should go on past frames that the Core holds after a restart when the
/// Core reports the overlap at a write, as with auto-commit.
TEST_F(ForwarderSpoolTest, GoesOnPastHeldFramesWhoseOverlapComesAtAWrite) {
    const auto header = task_header();
    write_segment(*this->spool, header, 4);
    const auto server = std::make_shared<GatedFactory>();
    server->auto_commit = true;
    server->hold({0, 1}, stamp(1));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(4)));
    ASSERT_AWAITED_SAME(server->written_values().size(), 5);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{2, 3}));
    auto values = server->written_values();
    std::ranges::sort(values);
    ASSERT_EQ(values, (std::vector<float>{0, 1, 2, 3, 4}));
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should go on past a queued frame that the Core holds, such as one that a
/// lost writer sent. The live writer opens with no start, so the Core reports the
/// overlap at a write and not at the open. It should send the frames after it through
/// the backlog writer and count none as dropped.
TEST_F(ForwarderSpoolTest, GoesOnPastAQueuedFrameThatTheCoreHolds) {
    const auto server = std::make_shared<GatedFactory>();
    server->auto_commit = true;
    server->hold({0}, stamp(0));
    // The Core refuses the subject, so the frames stay in the queue for the Core.
    server->lose(x::errors::SUBJECT_TAKEN);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    server->restore();
    server->allow(1000);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->persisted_values().size(), 2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->starts().front(), x::telem::Timestamp(0));
    ASSERT_EQ(server->written_values(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{1, 2}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should store the frames that it sent after a frame that the Core holds,
/// though the client reports the overlap several writes later and the Core keeps none
/// of the writes after it.
TEST_F(ForwarderSpoolTest, StoresTheFramesSentAfterAFrameThatTheCoreHolds) {
    const auto server = std::make_shared<GatedFactory>();
    server->auto_commit = true;
    server->overlap_late = 2;
    server->hold({0}, stamp(0));
    server->lose(x::errors::SUBJECT_TAKEN);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    server->restore();
    server->allow(1000);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(server->persisted_values().size(), 4);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written_values(), (std::vector<float>{0, 1, 2, 3, 4}));
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{1, 2, 3, 4}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep the frames that it sent since the last commit when the spool
/// is full at a live overlap, and store them once the spool takes them.
TEST_F(ForwarderSpoolTest, KeepsTheSentFramesWhenTheSpoolIsFullAtAnOverlap) {
    const auto server = std::make_shared<GatedFactory>();
    server->auto_commit = true;
    server->overlap_late = 2;
    server->hold({0}, stamp(0));
    // The writes of frames 0 to 3, which report the overlap of frame 0 at frame 3.
    server->allow(4);
    const auto full = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = [full] {
             if (full->load()) return refusal();
             return segment_header()();
         }}
    );
    ASSERT_NIL(forwarder.opened());
    *full = true;
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    // The next writer sends the kept frames again, and waits for the Core.
    server->await_started(5);
    *full = false;
    server->allow(1000);
    // The overlap repeats, and the spool takes the frames, so a retry ends the backoff.
    const auto stored = [&] {
        static_cast<void>(forwarder.retry());
        return server->persisted_values().size();
    };
    ASSERT_AWAITED_SAME(stored(), 4);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{1, 2, 3, 4}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should drop and count the frames that it sent since the last commit when
/// the spool refuses them at a repeated live overlap, so the next writer does not
/// send them again and the frames after them go on.
TEST_F(ForwarderSpoolTest, DropsTheSentFramesThatAFullSpoolRefusesAtARepeatedOverlap) {
    const auto server = std::make_shared<GatedFactory>();
    server->auto_commit = true;
    server->overlap_late = 2;
    server->hold({0}, stamp(0));
    server->allow(1000);
    const auto full = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = [full] {
             if (full->load()) return refusal();
             return segment_header()();
         }}
    );
    ASSERT_NIL(forwarder.opened());
    *full = true;
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    // The second writer sends frames 0 to 2 again, and the Core reports frame 0 again.
    const auto written = [&] {
        static_cast<void>(forwarder.retry());
        return server->written_values();
    };
    ASSERT_AWAITED_SAME(written().size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written_values(), (std::vector<float>{0, 3, 4}));
    ASSERT_EQ(forwarder.dropped().unspooled, 3);
}

/// @brief it should commit the frames that it sent once commit_interval passes after
/// a send with no frame after it, so the Core reports a held frame during a pause.
TEST_F(ForwarderSpoolTest, CommitsTheSentFramesDuringAPause) {
    const auto server = std::make_shared<GatedFactory>();
    server->auto_commit = true;
    // The writes never report the overlap, so only a commit does.
    server->overlap_late = 1000;
    server->hold({0}, stamp(0));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.commit_interval = x::telem::MILLISECOND,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_AWAITED_SAME(server->written_values().size(), 5);
    ASSERT_NIL(forwarder.close());
    // The live writer stores a frame that comes after the reopen.
    auto stored = server->written_values();
    std::ranges::sort(stored);
    ASSERT_EQ(stored, (std::vector<float>{0, 1, 2, 3, 4}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should back off and show the overlap on the task status when the Core
/// holds each live frame, as after the clock of the host steps back, and not reopen
/// for each frame. It should go on however long the overlaps last, and store the first
/// frame after them.
TEST_F(ForwarderSpoolTest, BacksOffWhileTheCoreHoldsEachLiveFrame) {
    const auto server = std::make_shared<GatedFactory>();
    server->auto_commit = true;
    std::vector<float> held(12);
    for (int i = 0; i < 12; i++)
        held[i] = static_cast<float>(i);
    server->hold(held, stamp(11));
    server->allow(1000);
    const auto warnings = std::make_shared<Warnings>();
    const auto clock = std::make_shared<TestClock>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header(),
         .clock = [clock] { return clock->now(); }}
    );
    const auto live_opens = [&server] {
        return std::ranges::count(server->starts(), x::telem::Timestamp(0));
    };
    // A retry ends a backoff only once the forwarder sees the overlap, which reads
    // the clock first.
    const auto retried_opens = [&] {
        static_cast<void>(forwarder.retry());
        return live_opens();
    };
    ASSERT_NIL(forwarder.opened());
    // The first writer reports the overlap of frame 0 at frame 1.
    ASSERT_NIL(forwarder.write(stamped(0)));
    ASSERT_NIL(forwarder.write(stamped(1)));
    ASSERT_AWAITED_SAME(live_opens(), 2);
    ASSERT_NIL(forwarder.write(stamped(2)));
    ASSERT_NIL(forwarder.write(stamped(3)));
    ASSERT_AWAITED(warned(*warnings, "The Core refused frames"));
    // The second overlap backs off, so frames 4 and 5 reach no writer.
    ASSERT_NIL(forwarder.write(stamped(4)));
    ASSERT_NIL(forwarder.write(stamped(5)));
    ASSERT_EQ(live_opens(), 2);
    // Each overlap comes within the refusal window of the last, and they go on for
    // longer than the window.
    clock->advance(std::chrono::seconds(40));
    ASSERT_AWAITED_SAME(retried_opens(), 3);
    ASSERT_NIL(forwarder.write(stamped(6)));
    ASSERT_NIL(forwarder.write(stamped(7)));
    ASSERT_AWAITED_SAME(retried_opens(), 4);
    clock->advance(std::chrono::seconds(40));
    ASSERT_NIL(forwarder.write(stamped(8)));
    ASSERT_NIL(forwarder.write(stamped(9)));
    ASSERT_AWAITED_SAME(retried_opens(), 5);
    clock->advance(std::chrono::seconds(40));
    ASSERT_NIL(forwarder.write(stamped(10)));
    ASSERT_NIL(forwarder.write(stamped(11)));
    ASSERT_AWAITED_SAME(retried_opens(), 6);
    ASSERT_NIL(forwarder.write(stamped(12)));
    ASSERT_AWAITED(std::ranges::contains(server->written_values(), 12.0f));
    ASSERT_NIL(forwarder.close());
}

/// @brief it should go on with no spool when the Core holds a live frame, count the
/// frames that the Core did not confirm, and store the frames after them.
TEST_F(ForwarderSpoolTest, GoesOnWithNoSpoolWhenTheCoreHoldsALiveFrame) {
    const auto server = std::make_shared<GatedFactory>();
    server->auto_commit = true;
    server->hold({0}, stamp(0));
    server->allow(1000);
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(server, {.channels = {1}}, {.warn = record(warnings)});
    ASSERT_NIL(forwarder.opened());
    // The writer reports the overlap of frame 0 at frame 1.
    ASSERT_NIL(forwarder.write(stamped(0)));
    ASSERT_NIL(forwarder.write(stamped(1)));
    // The status names the cause with the first loss.
    ASSERT_AWAITED(warned(*warnings, "The Core refused frames", "Dropped 1 frame"));
    ASSERT_NIL(forwarder.write(stamped(2)));
    ASSERT_AWAITED(std::ranges::contains(server->written_values(), 2.0f));
    ASSERT_NIL(forwarder.close());
}

/// @brief it should go on with no spool while the Core holds each live frame for longer
/// than the refusal window, and store the first frame after them.
TEST_F(ForwarderSpoolTest, GoesOnWithNoSpoolWhileTheCoreHoldsEachLiveFrame) {
    const auto server = std::make_shared<GatedFactory>();
    server->auto_commit = true;
    std::vector<float> held(12);
    for (int i = 0; i < 12; i++)
        held[i] = static_cast<float>(i);
    server->hold(held, stamp(11));
    server->allow(1000);
    const auto clock = std::make_shared<TestClock>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.commit_interval = x::telem::HOUR,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .clock = [clock] { return clock->now(); }}
    );
    // A retry ends a backoff only once the forwarder sees the overlap, which reads
    // the clock first.
    const auto retried_opens = [&] {
        static_cast<void>(forwarder.retry());
        return std::ranges::count(server->starts(), x::telem::Timestamp(0));
    };
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(stamped(0)));
    // Each frame reports the overlap of the one before it, and goes out again through
    // the next writer.
    for (int i = 1; i <= 12; i++) {
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
        ASSERT_AWAITED_SAME(retried_opens(), i + 1);
        clock->advance(std::chrono::seconds(12));
    }
    ASSERT_AWAITED(std::ranges::contains(server->written_values(), 12.0f));
    ASSERT_EQ(forwarder.dropped().unconfirmed, 12);
    // The status names the loss, and promises no second send that never comes.
    EXPECT_TRUE(std::ranges::any_of(warnings->snapshot(), [](const auto &w) {
        return w.first == "The Core refused frames" &&
               w.second.starts_with("The Driver goes on with newer frames.") &&
               w.second.contains("because an error came before the Core confirmed");
    }));
    ASSERT_NIL(forwarder.close());
}

/// @brief it should send live frames while a search open for the first frame the Core
/// does not hold fails, and go on past the held frames once a search open succeeds.
TEST_F(ForwarderSpoolTest, RetriesTheSearchPastHeldFramesWhenASearchOpenFails) {
    const auto header = task_header();
    write_segment(*this->spool, header, 8);
    const auto server = std::make_shared<GatedFactory>();
    server->hold({0, 1, 2}, stamp(2));
    server->fail_checks = true;
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(8)));
    ASSERT_AWAITED_SAME(server->written.load(), 1);
    ASSERT_GE(server->overlapped_opens.load(), 1);
    ASSERT_TRUE(server->persisted_values().empty());
    server->fail_checks = false;
    ASSERT_AWAITED_SAME(server->written_values().size(), 9);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{3, 4, 5, 6, 7}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should open each check of a held search on the channels and the time
/// groups of its task.
TEST_F(ForwarderSpoolTest, OpensTheChecksOfAHeldSearchWithItsTimeGroups) {
    auto header = task_header();
    header.time_groups = {{1}};
    write_segment(*this->spool, header, 8);
    const auto server = std::make_shared<GatedFactory>();
    server->hold({0, 1, 2}, stamp(2));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}, .time_groups = {{1}}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(8)));
    ASSERT_AWAITED_SAME(server->written_values().size(), 9);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{3, 4, 5, 6, 7}));
    const auto checks = server->checks();
    ASSERT_FALSE(checks.empty());
    for (const auto &config: checks) {
        EXPECT_EQ(config.channels, (std::vector<synnax::channel::Key>{1}));
        EXPECT_EQ(
            config.time_groups,
            (std::vector<std::vector<synnax::channel::Key>>{{1}})
        );
        EXPECT_EQ(config.authorities, (std::vector<x::control::Authority>{0}));
    }
}

/// @brief it should leave out late samples on its live writer only, since the Core
/// refuses that on the persist only writers of a replay and of its held search.
TEST_F(ForwarderSpoolTest, LeavesOutLateSamplesOnTheLiveWriterOnly) {
    const auto header = task_header();
    write_segment(*this->spool, header, 8);
    const auto server = std::make_shared<GatedFactory>();
    server->hold({0, 1, 2}, stamp(2));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}, .on_late = [](const synnax::framer::LateSamples &) {}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(8)));
    ASSERT_AWAITED_SAME(server->written_values().size(), 9);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{3, 4, 5, 6, 7}));
    ASSERT_FALSE(server->checks().empty());
    ASSERT_GT(server->late_opens.load(), 0);
}

/// @brief it should send the spill frames that lack channels when its live writer
/// leaves out late samples.
TEST_F(ForwarderSpoolTest, SendsAnUnstoredSpillBesideAWriterThatLeavesOutLateSamples) {
    const auto server = std::make_shared<GatedFactory>();
    auto calls = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}, .on_late = [](const synnax::framer::LateSamples &) {}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .spool = this->spool,
         .segment_header = refused_after_claim(calls, trio_header()),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(trio_frame(0)));
    server->await_started(1);
    constexpr int frames = 20;
    // Once the spool refuses, the writes wait for the Core.
    std::thread writes([&forwarder] {
        for (int i = 1; i < frames; i++)
            ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    });
    ASSERT_AWAITED_AT_LEAST(calls->load(), 2);
    server->allow(frames);
    writes.join();
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_GT(server->persisted_values().size(), 0);
}

/// @brief it should end a search open that the Core does not answer at the drain
/// deadline, so a stop does not wait on it.
TEST_F(ForwarderSpoolTest, EndsASearchOpenAtTheDrainDeadline) {
    const auto header = task_header();
    write_segment(*this->spool, header, 8);
    const auto server = std::make_shared<GatedFactory>();
    server->hold({0, 1, 2}, stamp(2));
    server->block_checks = true;
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(8)));
    ASSERT_AWAITED_SAME(server->blocked_checks.load(), 1);
    std::atomic<bool> closed = false;
    std::thread closer([&] {
        ASSERT_NIL(forwarder.close());
        closed = true;
    });
    x::defer::defer join([&closer] { closer.join(); });
    // A failed check must not leave the close waiting.
    x::defer::defer release([&server] { server->release_checks(); });
    ASSERT_AWAITED(closed.load());
    auto delivered = server->written_values();
    for (const auto v: this->spooled())
        delivered.push_back(v);
    std::ranges::sort(delivered);
    delivered.erase(std::ranges::unique(delivered).begin(), delivered.end());
    ASSERT_EQ(delivered, (std::vector<float>{0, 1, 2, 3, 4, 5, 6, 7, 8}));
}

/// @brief it should find the first frame that the Core does not hold, such as after a
/// lost writer or a restart, with a few writer opens and not one for each held frame.
TEST_F(ForwarderSpoolTest, FindsTheFirstUnheldFrameWithFewOpens) {
    const auto header = task_header();
    constexpr int frames = 64;
    constexpr int held = 30;
    write_segment(*this->spool, header, frames);
    const auto server = std::make_shared<GatedFactory>();
    std::vector<float> held_values;
    held_values.reserve(held);
    for (int i = 0; i < held; i++)
        held_values.push_back(static_cast<float>(i));
    server->hold(held_values, stamp(held - 1));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(frames)));
    ASSERT_AWAITED_SAME(server->written_values().size(), frames + 1);
    ASSERT_NIL(forwarder.close());
    std::vector<float> want;
    want.reserve(frames + 1);
    for (int i = 0; i <= frames; i++)
        want.push_back(static_cast<float>(i));
    auto values = server->written_values();
    std::ranges::sort(values);
    ASSERT_EQ(values, want);
    const auto persisted = server->persisted_values();
    ASSERT_EQ(persisted, std::vector(want.begin() + held, want.end() - 1));
    // A binary search over the 64 sent frames takes about 6 opens.
    ASSERT_LE(
        server->starts().size() + server->persisted_starts().size() +
            server->overlapped_opens.load(),
        12
    );
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should send the marked frames of a replay together once the Core takes
/// the first of them, since the Core then holds none of the rest.
TEST_F(ForwarderSpoolTest, SendsMarkedFramesTogetherOnceTheCoreTakesOne) {
    const auto header = task_header();
    constexpr int frames = 64;
    std::uint64_t key = 0;
    {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (int i = 0; i < frames; i++)
            ASSERT_NIL(writer->write(stamped(static_cast<float>(i))));
        ASSERT_NIL(writer->close());
        key = writer->segments().front();
    }
    {
        // An earlier writer sent every frame, and the Core lost all of them.
        const auto reader = ASSERT_NIL_P(this->spool->open_reader(key));
        for (int i = 0; i < frames; i++)
            ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        reader->mark_sent();
    }
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.commit_interval = x::telem::HOUR,
         .spool = this->spool,
         .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(frames)));
    ASSERT_AWAITED_SAME(server->written_values().size(), frames + 1);
    ASSERT_NIL(forwarder.close());
    std::vector<float> want;
    want.reserve(frames + 1);
    for (int i = 0; i <= frames; i++)
        want.push_back(static_cast<float>(i));
    // The live writer sends the newest frame beside the backlog, in no set order.
    auto values = server->written_values();
    std::ranges::sort(values);
    ASSERT_EQ(values, want);
    ASSERT_EQ(server->persisted_values(), std::vector(want.begin(), want.end() - 1));
    // One commit for the first marked frame, one for the rest, and a few for the
    // opens and the close.
    ASSERT_LE(server->commits.load(), 6);
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should back off, and not open again at once, when it fails to store the
/// read offset past a held frame that an earlier writer sent.
TEST_F(ForwarderSpoolTest, BacksOffWhenItCannotStoreTheOffsetPastAHeldFrame) {
    auto failed = std::make_shared<std::atomic<int>>(0);
    const std::shared_ptr local = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir / "offsets",
            .on_create = [failed](const std::filesystem::path &path) {
                if (path.extension() != ".offset") return x::errors::NIL;
                ++*failed;
                return x::errors::Error("disk", "full");
            },
        })
    );
    const auto header = task_header();
    write_segment(*local, header, 4);
    const auto server = std::make_shared<GatedFactory>();
    server->hold({0, 1}, stamp(1));
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = local,
         .segment_header = fixed_header(header)}
    );
    ASSERT_AWAITED_SAME(failed->load(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(failed->load(), 1);
    // One open for the first replay, and one that commits the held frame alone.
    ASSERT_EQ(server->starts().size(), 2);
}

/// @brief it should give the rest of a backlog after the frames the Core holds to the
/// drainer when it stops past the drain deadline.
TEST_F(ForwarderSpoolTest, SharesAReplayWithHeldFramesPastTheDrainDeadline) {
    const auto header = task_header();
    write_segment(*this->spool, header, 4);
    const auto server = std::make_shared<GatedFactory>();
    server->hold({0, 1}, stamp(1));
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .spool = this->spool,
         .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(stamped(4)));
    ASSERT_AWAITED_SAME(server->started.load(), 1);
    std::thread closer([&] { ASSERT_NIL(forwarder.close()); });
    ASSERT_AWAITED(server->cancelled());
    server->allow(1000);
    closer.join();
    // The search skips the frames the Core holds, and the live writer sends frame 4.
    ASSERT_EQ(this->spooled(), (std::vector<float>{2, 3}));
    ASSERT_EQ(server->written_values(), (std::vector<float>{0, 1, 4}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should not count the frames of a replay as dropped for a live write
/// that the Core refused before the spill.
TEST_F(ForwarderSpoolTest, KeepsAnEarlierLiveRefusalOutOfAReplay) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .commit_interval = x::telem::HOUR,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    server->refuse_writes = true;
    ASSERT_NIL(forwarder.write(frame(0)));
    server->allow(1);
    ASSERT_AWAITED_SAME(server->refused.load(), 1);
    server->refuse_writes = false;
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_AWAITED_SAME(server->started.load(), 2);
    constexpr int frames = 20;
    for (int i = 2; i < frames; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->allow(1000);
    ASSERT_AWAITED_SAME(server->written.load(), frames - 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should spill only the channels that its filter keeps.
TEST_F(ForwarderSpoolTest, SpillsOnlyWhatItsFilterKeeps) {
    const auto server = std::make_shared<StuckFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .spool = this->spool,
         .segment_header = segment_header(),
         .filter = [](const x::telem::Frame &fr) {
             if (static_cast<int>(fr.at<float>(1, 0)) % 2 == 1)
                 return x::telem::Frame();
             return fr.shallow_copy();
         }}
    );
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    auto spooled = this->spooled();
    std::ranges::sort(spooled);
    ASSERT_EQ(spooled, (std::vector<float>{0, 2, 4, 6, 8}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should spill with each frame the channels that its filter dropped.
TEST_F(ForwarderSpoolTest, SpillsTheChannelsItsFilterDrops) {
    const auto server = std::make_shared<StuckFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1, 2}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .spool = this->spool,
         .segment_header = pair_header(),
         .filter = drop_second()}
    );
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(forwarder.write(pair_frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    auto spooled = this->spooled();
    std::ranges::sort(spooled);
    ASSERT_EQ(spooled, (std::vector<float>{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}));
    for (const auto &dropped: this->dropped())
        ASSERT_EQ(dropped, std::vector<std::uint32_t>{2});
}

/// @brief it should send a spill whose frames lack channels that the authority filter
/// dropped through the backlog writer, and not through the live writer.
TEST_F(ForwarderSpoolTest, SendsASpillWithDroppedChannelsThroughTheBacklogWriter) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .spool = this->spool,
         .segment_header = trio_header(),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    constexpr int frames = 20;
    ASSERT_NIL(forwarder.write(trio_frame(0)));
    server->await_started(1);
    for (int i = 1; i < frames; i++)
        ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    server->allow(frames);
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_GT(server->persisted_values().size(), 0);
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should send the frames of a spill that the spool refuses and that lack
/// channels that the authority filter dropped through a writer on the channels they
/// keep.
TEST_F(ForwarderSpoolTest, SendsAnUnstoredSpillWithDroppedChannelsThroughABacklog) {
    const auto server = std::make_shared<GatedFactory>();
    auto calls = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .spool = this->spool,
         .segment_header = refused_after_claim(calls, trio_header()),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(trio_frame(0)));
    server->await_started(1);
    constexpr int frames = 20;
    // Once the spool refuses, the writes wait for the Core.
    std::thread writes([&forwarder] {
        for (int i = 1; i < frames; i++)
            ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    });
    ASSERT_AWAITED_AT_LEAST(calls->load(), 2);
    server->allow(frames);
    writes.join();
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_GT(server->persisted_values().size(), 0);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should send the spill frames that the spool refused, and that lack the
/// same channels, through one writer with one commit.
TEST_F(ForwarderSpoolTest, SendsTheUnstoredFramesOfASpillThroughOneWriter) {
    const auto server = std::make_shared<GatedFactory>();
    const auto forwarder = this->unstored_spill(server, {{1, 2, 3}});
    ASSERT_AWAITED_SAME(server->written.load(), SPILL_FRAMES);
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(server->written_values(), first_values(SPILL_FRAMES));
    // One writer for frame 0, which starts the queue, and one for the spill.
    ASSERT_EQ(server->persisted_starts().size(), 2);
    ASSERT_EQ(server->commits.load() - server->live_commits.load(), 2);
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should send each unstored spill frame of more than one time group through
/// a writer of its own, since the Core can store one group of a refused commit.
TEST_F(ForwarderSpoolTest, SendsUnstoredFramesOfSeveralTimeGroupsAlone) {
    const auto server = std::make_shared<GatedFactory>();
    const auto forwarder = this->unstored_spill(server, {{1, 2}, {3}});
    ASSERT_AWAITED_SAME(server->written.load(), SPILL_FRAMES);
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(server->written_values(), first_values(SPILL_FRAMES));
    ASSERT_GT(server->persisted_starts().size(), 10);
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should store the unstored spill frames before one that the Core refuses,
/// and keep that frame and the ones after it, when it sent all of them together.
TEST_F(ForwarderSpoolTest, StoresTheUnstoredFramesBeforeARefusedOne) {
    const auto server = std::make_shared<GatedFactory>();
    constexpr size_t held = 15;
    server->held_values = {held, held};
    const auto forwarder = this->unstored_spill(server, {{1, 2, 3}});
    // The commit of the group, of the frame alone, and of the backlog writer.
    ASSERT_AWAITED_AT_LEAST(server->held_commits.load(), 3);
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(server->written_values(), first_values(held));
    ASSERT_EQ(forwarder->dropped().total(), 0);
    ASSERT_FALSE(this->spool->segments().empty());
}

/// @brief it should drop only the unstored spill frame that is too large for the Core,
/// whether it sends the frames through the live writer or one of their own.
TEST_F(ForwarderSpoolTest, DropsOnlyTheUnstoredSpillFrameThatIsTooLarge) {
    for (const bool dropping: {false, true}) {
        SCOPED_TRACE(dropping);
        const auto server = std::make_shared<GatedFactory>();
        server->max_samples = 10;
        constexpr size_t large = 15;
        const auto forwarder = this->unstored_spill(
            server,
            {{1, 2, 3}},
            dropping,
            100000,
            large
        );
        ASSERT_AWAITED_SAME(server->written.load(), SPILL_FRAMES - 1);
        ASSERT_NIL(forwarder->close());
        auto want = first_values(SPILL_FRAMES);
        want.erase(want.begin() + large);
        ASSERT_EQ(server->written_values(), want);
        ASSERT_EQ(forwarder->dropped().refused, 1);
        ASSERT_EQ(forwarder->dropped().total(), 1);
    }
}

/// @brief it should keep the unstored spill frames that it sent since the last commit
/// when the Core is lost at a later write, in order with the frames after them.
TEST_F(ForwarderSpoolTest, KeepsTheSentUnstoredFramesWhenTheCoreIsLostAtAWrite) {
    const auto server = std::make_shared<GatedFactory>();
    const auto
        forwarder = this->unstored_spill(server, {{1, 2, 3}}, false, SPILL_FRAMES - 1);
    server->await_started(SPILL_FRAMES);
    const auto confirmed = server->committed.load();
    server->lose();
    ASSERT_NIL(forwarder->close());
    auto want = first_values(SPILL_FRAMES);
    want.erase(want.begin(), want.begin() + static_cast<std::ptrdiff_t>(confirmed));
    ASSERT_GT(want.size(), 1);
    ASSERT_EQ(this->spooled(), want);
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should keep the shared budget within its size when the Core is lost while
/// it sends a large spill that the spool refuses, and the spool stays full.
TEST_F(ForwarderSpoolTest, KeepsTheBudgetWhenTheCoreIsLostInALargeUnstoredSpill) {
    const auto server = std::make_shared<GatedFactory>();
    const auto budget = std::make_shared<Budget>(size_t{1024} * 1024);
    constexpr size_t frames = 40;
    const auto large = [](const float value) {
        return x::telem::Frame(1, x::telem::Series(std::vector<float>(25000, value)));
    };
    const auto
        forwarder = this->unstored_frames(server, budget, frames, large, 38, true);
    server->await_started(39);
    server->lose();
    // The forwarder puts the sent frames back in the queue before the next open.
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    ASSERT_LE(budget->used(), budget->size());
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(budget->used(), 0);
    ASSERT_EQ(budget->held_sent(), 0);
}

/// @brief it should send a long spill that the spool refuses in order, with at most
/// 1,024 frames between two commits.
TEST_F(ForwarderSpoolTest, CommitsALongUnstoredSpillWithinTheBounds) {
    const auto server = std::make_shared<GatedFactory>();
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    constexpr size_t frames = 3000;
    const auto forwarder = this->unstored_frames(
        server,
        budget,
        frames,
        stamped,
        frames,
        false
    );
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder->close());
    ASSERT_LE(server->most_uncommitted.load(), 1024);
    ASSERT_EQ(server->written_values(), first_values(frames));
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should keep only the unstored spill frames since the last commit, in
/// order, when the disk of the Core fills after it committed a part of the spill.
TEST_F(ForwarderSpoolTest, KeepsTheUnstoredFramesAfterACommitWhenTheDiskFills) {
    const auto server = std::make_shared<GatedFactory>();
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    constexpr size_t frames = 3000;
    const auto
        forwarder = this->unstored_frames(server, budget, frames, stamped, 1500, false);
    x::defer::defer release([&server] { server->allow_all(); });
    server->await_started(1501);
    const auto confirmed = server->committed.load();
    ASSERT_GT(confirmed, 100);
    server->disk_full = true;
    server->allow_all();
    ASSERT_AWAITED_AT_LEAST(server->disk_full_writes.load(), 1);
    ASSERT_NIL(forwarder->close());
    auto want = first_values(frames);
    want.erase(want.begin(), want.begin() + static_cast<std::ptrdiff_t>(confirmed));
    ASSERT_EQ(this->spooled(), want);
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should send again only the unstored spill frame that the Core did not take
/// when the Core is lost at the commit of the spill.
TEST_F(ForwarderSpoolTest, SendsTheUnstoredFramesOfALostCommitThatTheCoreLacks) {
    const auto server = std::make_shared<GatedFactory>();
    const auto
        forwarder = this->unstored_spill(server, {{1, 2, 3}}, false, SPILL_FRAMES - 1);
    server->await_started(SPILL_FRAMES);
    // The write of the last frame returns no error, and the commit after it fails.
    server->lose_next_write = true;
    server->allow(1);
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    ASSERT_EQ(server->written_values(), first_values(SPILL_FRAMES - 1));
    server->restore();
    server->allow_all();
    // A refused commit takes its frames out of written_values() again.
    ASSERT_AWAITED_SAME(server->committed.load(), SPILL_FRAMES);
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(server->written_values(), first_values(SPILL_FRAMES));
    ASSERT_EQ(server->persisted_values(), std::vector{SPILL_FRAMES - 1.0F});
    ASSERT_EQ(forwarder->dropped().total(), 0);
}

/// @brief it should count the unstored spill frames as uncontrolled when their commit
/// on the live writer lacks control.
TEST_F(ForwarderSpoolTest, CountsTheUnstoredFramesOfALiveCommitWithoutControl) {
    const auto server = std::make_shared<GatedFactory>();
    const auto
        forwarder = this->unstored_spill(server, {{1, 2, 3}}, false, SPILL_FRAMES - 1);
    server->await_started(SPILL_FRAMES);
    const auto confirmed = server->committed.load();
    server->uncontrolled = true;
    server->allow(1);
    ASSERT_AWAITED_SAME(forwarder->dropped().uncontrolled, SPILL_FRAMES - confirmed);
    ASSERT_NIL(forwarder->close());
    ASSERT_EQ(forwarder->dropped().total(), SPILL_FRAMES - confirmed);
}

/// @brief it should count a spill frame that the spool refused as uncontrolled when
/// the Core refuses it for control, and go on.
TEST_F(ForwarderSpoolTest, CountsAnUnstoredSpillFrameThatTheCoreRefusesForControl) {
    const auto server = std::make_shared<GatedFactory>();
    auto calls = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}, .time_groups = {{1, 2, 3}}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .spool = this->spool,
         .segment_header = refused_after_claim(calls, trio_header()),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(trio_frame(0)));
    server->await_started(1);
    constexpr int frames = 20;
    std::thread writes([&forwarder] {
        for (int i = 1; i < frames; i++)
            ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    });
    ASSERT_TRUE(
        awaited([&] { return at_least(calls->load(), 2); }, "calls->load() >= 2")
    );
    server->uncontrolled = true;
    server->allow(frames);
    writes.join();
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    const auto persisted = server->persisted_values().size();
    ASSERT_GT(persisted, 0);
    ASSERT_AWAITED_AT_LEAST(forwarder.dropped().uncontrolled, persisted);
    ASSERT_EQ(forwarder.dropped().failed, 0);
    ASSERT_EQ(forwarder.dropped().uncontrolled, persisted);
    server->uncontrolled = false;
    server->allow(1);
    ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(frames))));
    ASSERT_AWAITED_SAME(server->written.load(), frames + 1);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should count a spill frame that the spool refused as uncontrolled when
/// the Core refuses the open of its writer for control, and go on.
TEST_F(ForwarderSpoolTest, CountsAnUnstoredSpillFrameWhoseOpenTheCoreRefuses) {
    const auto server = std::make_shared<GatedFactory>();
    auto calls = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}, .time_groups = {{1, 2, 3}}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .spool = this->spool,
         .segment_header = refused_after_claim(calls, trio_header()),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(trio_frame(0)));
    server->await_started(1);
    constexpr int frames = 20;
    std::thread writes([&forwarder] {
        for (int i = 1; i < frames; i++)
            ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    });
    ASSERT_TRUE(
        awaited([&] { return at_least(calls->load(), 2); }, "calls->load() >= 2")
    );
    server->held_opens = true;
    server->allow(frames);
    writes.join();
    ASSERT_AWAITED(same(
        server->written.load() + forwarder.dropped().uncontrolled,
        static_cast<size_t>(frames)
    ));
    ASSERT_GE(server->held_open_count.load(), 1);
    ASSERT_EQ(forwarder.dropped().uncontrolled, server->held_open_count.load());
    ASSERT_EQ(forwarder.dropped().failed, 0);
    server->held_opens = false;
    server->allow(1);
    const auto written = server->written.load();
    ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(frames))));
    ASSERT_AWAITED_SAME(server->written.load(), written + 1);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should send the frames that it queued before its first open and that lack
/// channels the authority filter dropped through writers on the channels they keep,
/// a bounded number of frames to each, and not through the live writer.
TEST_F(ForwarderSpoolTest, SendsQueuedFramesWithDroppedChannelsThroughTheirOwnWriters) {
    const auto server = std::make_shared<GatedFactory>();
    server->hold_opens = true;
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}},
        {.budget = std::make_shared<Budget>(size_t{64} << 20),
         .spool = this->spool,
         .segment_header = trio_header(),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] {
        server->release_opens();
        server->allow(100'000);
    });
    // More than one writer of kept frames commits.
    constexpr int frames = 1100;
    for (int i = 0; i < frames; i++)
        ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    server->release_opens();
    server->allow(frames);
    ASSERT_AWAITED_SAME(server->written.load(), frames);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values().size(), frames);
    ASSERT_EQ(server->persisted_starts().size(), 2);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep the queued frames that lack channels the authority filter
/// dropped while the disk of the Core is full, and store them once the disk has room.
TEST_F(ForwarderSpoolTest, KeepsQueuedFramesWithDroppedChannelsOnAFullDisk) {
    const auto server = std::make_shared<GatedFactory>();
    server->hold_opens = true;
    server->disk_full = true;
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = trio_header(),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] {
        server->release_opens();
        server->allow(1000);
    });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    server->release_opens();
    server->allow(100000);
    ASSERT_AWAITED_AT_LEAST(server->disk_full_writes.load(), 2);
    ASSERT_NIL(forwarder.write(trio_frame(3)));
    ASSERT_AWAITED_SAME(server->streamed_count.load(), 1);
    server->disk_full = false;
    ASSERT_AWAITED_SAME(server->persisted_values().size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{0, 1, 2}));
    // The live writer goes on, and opens once.
    ASSERT_EQ(server->starts().size(), 1);
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should count the queued frames that lack channels the authority filter
/// dropped when neither the full disk of the Core nor the spool takes them.
TEST_F(ForwarderSpoolTest, CountsQueuedFramesWithDroppedChannelsOnAFullDisk) {
    const auto server = std::make_shared<GatedFactory>();
    server->hold_opens = true;
    server->disk_full = true;
    auto calls = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}},
        {.spool = this->spool,
         .segment_header = refused_after_claim(calls, trio_header()),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] {
        server->release_opens();
        server->allow(1000);
    });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    server->release_opens();
    server->allow(1000);
    ASSERT_AWAITED_SAME(forwarder.dropped().unspooled, 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_TRUE(server->persisted_values().empty());
    ASSERT_EQ(forwarder.dropped().total(), 3);
}

/// @brief it should mark the Core unreachable when the open after a reopen for a spill
/// fails, so later writes do not wait for the Core.
TEST_F(ForwarderSpoolTest, MarksTheCoreUnreachableWhenTheReopenForASpillFails) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose_at_open = 2;
    auto calls = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .spool = this->spool,
         .segment_header = refused_after_claim(calls, trio_header()),
         .filter = drop_second_while(std::make_shared<std::atomic<bool>>(true))}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.write(trio_frame(0)));
    server->await_started(1);
    constexpr int frames = 20;
    std::thread spilled([&forwarder] {
        for (int i = 1; i < frames; i++)
            ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
    });
    x::defer::defer join_spilled([&] {
        forwarder.interrupt();
        spilled.join();
    });
    ASSERT_TRUE(
        awaited([&] { return at_least(calls->load(), 2); }, "calls->load() >= 2")
    );
    server->allow(frames);
    ASSERT_AWAITED_AT_LEAST(server->failed_opens.load(), 1);
    std::atomic<int> done = 0;
    std::thread later([&forwarder, &done] {
        for (int i = frames; i < 2 * frames; i++) {
            ASSERT_NIL(forwarder.write(trio_frame(static_cast<float>(i))));
            done++;
        }
    });
    x::defer::defer join_later([&] {
        forwarder.interrupt();
        later.join();
    });
    ASSERT_TRUE(
        awaited([&] { return same(done.load(), frames); }, "done.load() == frames")
    );
}

/// @brief it should keep the spilled frames when only the disk sync of the spill
/// segment fails, as they are in the file.
TEST_F(ForwarderSpoolTest, KeepsSpilledFramesOfAFailedSync) {
    const auto server = std::make_shared<StuckFactory>();
    const std::shared_ptr<spool::Spool> failing = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir / "failing",
            .on_sync = [](const x::errors::Error &) {
                return x::errors::Error("test.disk", "disk failed");
            },
        })
    );
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .spool = failing,
         .segment_header = segment_header()}
    );
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    EXPECT_EQ(forwarder.dropped().total(), 0);
    std::vector<float> values;
    for (const auto key: failing->segments()) {
        const auto reader = ASSERT_NIL_P(failing->open_reader(key));
        while (true) {
            const auto fr = ASSERT_NIL_P(reader->read());
            if (!fr.has_value()) break;
            values.push_back(fr.value().at<float>(1, 0));
        }
    }
    std::ranges::sort(values);
    ASSERT_EQ(values, (std::vector<float>{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}));
}

/// @brief it should spill the frames written before an authority change with the
/// filter from before the change, also when the spill stores them after it.
TEST_F(ForwarderSpoolTest, SpillsFramesBeforeAChangeWithTheFilterBeforeIt) {
    const auto server = std::make_shared<StuckFactory>();
    auto handed_off = std::make_shared<std::atomic<bool>>(false);
    auto entered = std::make_shared<std::promise<void>>();
    auto release = std::make_shared<std::promise<void>>();
    auto released = release->get_future().share();
    auto calls = std::make_shared<std::atomic<int>>(0);
    // A write filters on this thread while the Core is unreachable, so the spec writes
    // once the Core is open, and the filter waits only when the forwarder calls it.
    const auto spec = std::this_thread::get_id();
    auto opened = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .on_open = [opened] { *opened = true; },
         .spool = this->spool,
         .segment_header = segment_header(),
         .filter =
             [=](const x::telem::Frame &fr) {
                 if (std::this_thread::get_id() != spec && (*calls)++ == 0) {
                     entered->set_value();
                     released.wait();
                 }
                 if (handed_off->load()) return x::telem::Frame();
                 return fr.shallow_copy();
             }}
    );
    ASSERT_AWAITED(opened->load());
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    entered->get_future().wait();
    std::thread change([&] {
        ASSERT_NIL(forwarder.set_authority(
            {.keys = {1}, .authorities = {0}},
            [](const x::telem::Frame &fr) { return fr.shallow_copy(); }
        ));
        *handed_off = true;
    });
    release->set_value();
    change.join();
    ASSERT_NIL(forwarder.close());
    auto spooled = this->spooled();
    std::ranges::sort(spooled);
    ASSERT_EQ(spooled, (std::vector<float>{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief a Core that refuses a frame on channel 1 older than the last one it took, as
/// the Core refuses times out of order.
class OrderedCore final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    x::telem::Timestamp last{0};
    std::vector<float> values;
    std::vector<float> others;

    class Writer final : public ::driver::pipeline::Writer {
        OrderedCore &core;
        bool wrote = false;
        /// @brief true while the frames since the last commit hold no channel 1.
        bool others_only = true;
        /// @brief the values and the last time at the last commit. A refused commit
        /// drops the values after it.
        size_t committed_size;
        x::telem::Timestamp committed_last;
        size_t committed_others;

    public:
        explicit Writer(OrderedCore &core):
            core(core),
            committed_size(core.values.size()),
            committed_last(core.last),
            committed_others(core.others.size()) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            if (this->core.down) return freighter::UNREACHABLE;
            if (this->core.writes_left.fetch_sub(1) == 0) {
                this->core.down = true;
                return freighter::UNREACHABLE;
            }
            std::lock_guard lock(this->core.mu);
            for (size_t i = 0; i < fr.size(); i++) {
                const auto &series = fr.series->at(i);
                if (fr.channels->at(i) != 1) {
                    this->core.others.push_back(series.at<float>(0));
                    continue;
                }
                this->others_only = false;
                if (series.time_range.start < this->core.last)
                    return x::errors::Error(x::errors::VALIDATION, "time out of order");
                this->core.last = series.time_range.start;
                this->core.values.push_back(series.at<float>(0));
            }
            this->wrote = true;
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error
        set_authority(const ::driver::pipeline::Authorities &) override {
            if (this->core.down) return freighter::UNREACHABLE;
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error commit() override {
            if (this->core.down) return freighter::UNREACHABLE;
            if (!std::exchange(this->wrote, false)) return x::errors::NIL;
            std::lock_guard lock(this->core.mu);
            const bool others_only = std::exchange(this->others_only, true);
            if (others_only && this->core.held_other_commits > 0) {
                --this->core.held_other_commits;
                this->core.others.resize(this->committed_others);
                return x::errors::Error(x::errors::HELD_WRITE, "held");
            }
            if (this->core.refuse_commits > 0) {
                --this->core.refuse_commits;
                this->core.values.resize(this->committed_size);
                this->core.last = this->committed_last;
                return x::errors::Error(x::errors::VALIDATION, "time out of order");
            }
            this->committed_size = this->core.values.size();
            this->committed_last = this->core.last;
            this->committed_others = this->core.others.size();
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    /// @brief true while each open and write fails as unreachable.
    std::atomic<bool> down = true;
    /// @brief the next commits after a write that fail as not valid.
    std::atomic<int> refuse_commits = 0;
    /// @brief the next commits of frames without channel 1 that another writer holds.
    std::atomic<int> held_other_commits = 0;
    /// @brief the writes the Core takes before it goes down. Negative means no limit.
    std::atomic<int> writes_left = -1;
    /// @brief the writers that opened.
    std::atomic<int> opens = 0;

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        if (this->down) return {nullptr, freighter::UNREACHABLE};
        ++this->opens;
        std::lock_guard lock(this->mu);
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }

    /// @brief makes the Core hold a frame on channel 1 at time.
    void hold(const x::telem::Timestamp time) {
        std::lock_guard lock(this->mu);
        this->last = time;
    }

    /// @returns the values that the Core took on channel 1, in order.
    std::vector<float> taken() {
        std::lock_guard lock(this->mu);
        return this->values;
    }

    /// @returns the values that the Core took on the other channels, in order.
    std::vector<float> taken_others() {
        std::lock_guard lock(this->mu);
        return this->others;
    }
};

/// @returns a frame of value on channel 1 with a time range that starts at time.
x::telem::Frame at(const float value, const x::telem::Timestamp time) {
    auto series = x::telem::Series(value);
    series.time_range = {time, time + x::telem::TimeSpan(1)};
    x::telem::Frame fr;
    fr.emplace(1, std::move(series));
    return fr;
}

/// @returns at(value, time) with a value on channel too.
x::telem::Frame
at(const float value,
   const x::telem::Timestamp time,
   const synnax::channel::Key channel) {
    auto fr = at(value, time);
    auto series = x::telem::Series(value);
    series.time_range = {time, time + x::telem::TimeSpan(1)};
    fr.emplace(channel, std::move(series));
    return fr;
}

/// @returns a segment header for float32 channels.
SegmentHeader header_of(const std::vector<synnax::channel::Key> &channels) {
    return [channels] {
        spool::Header header{.cluster = x::uuid::create(), .channels = channels};
        header.data_types.assign(channels.size(), x::telem::FLOAT32_T);
        return std::pair{header, x::errors::NIL};
    };
}

/// @returns the config of a writer of channel 1 at authority, with subject name.
synnax::framer::WriterConfig
taker(const std::string &name, const x::control::Authority authority) {
    return {
        .channels = {1},
        .authorities = {authority},
        .subject = control::testutil::writer_subject({.key = name, .name = name}),
    };
}

/// @returns a config that spools channel 1 to spool and backs off for an hour after a
/// failed open.
ForwarderConfig
hour_backoff(const std::shared_ptr<spool::Spool> &spool, Warn warn = {}) {
    return {
        .warn = std::move(warn),
        .breaker = {.base_interval = x::telem::HOUR},
        .spool = spool,
        .segment_header = header_of({1}),
    };
}

/// @returns true once a writer has a mark on channel in the order of spool.
bool marked(spool::Spool &spool, const synnax::channel::Key channel) {
    auto &order = spool.order();
    return order.blocked(order.owner(), {channel}, x::telem::TIMESTAMP_MAX);
}

constexpr auto TURN_WARNING = "Waiting for frames from another task";

/// @brief it should send the frames that one forwarder wrote to a channel during an
/// outage before the later frames of another forwarder that took the channel, also
/// when the later one reopens first.
TEST_F(ForwarderSpoolTest, SendsAHandOffOfAnOutageInTimeOrder) {
    const auto core = std::make_shared<OrderedCore>();
    const auto low_warnings = std::make_shared<Warnings>();
    Forwarder high(
        core,
        {.channels = {1, 2},
         .subject = control::testutil::writer_subject({.key = "high", .name = "high"})},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 2})}
    );
    const auto low_budget = std::make_shared<Budget>(OutageConfig{}.queue_size);
    Forwarder low(
        core,
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "low", .name = "low"})},
        {.budget = low_budget,
         .warn = record(low_warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1})}
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    for (int i = 1; i <= 5; i++)
        ASSERT_NIL(
            high.write(at(static_cast<float>(i), base + x::telem::MILLISECOND * i))
        );
    ASSERT_NIL(high.set_authority({.keys = {}, .authorities = {0}}));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    const auto later = x::telem::Timestamp::now();
    for (int i = 6; i <= 10; i++)
        ASSERT_NIL(
            low.write(at(static_cast<float>(i), later + x::telem::MILLISECOND * i))
        );
    // Until low stores its frames, its first open can still reach the Core.
    ASSERT_TRUE(
        awaited([&] { return same(low_budget->used(), 0); }, "low_budget->used() == 0")
    );
    core->down = false;
    ASSERT_TRUE(low.retry());
    ASSERT_AWAITED(warned(*low_warnings, TURN_WARNING));
    ASSERT_TRUE(core->taken().empty());
    ASSERT_TRUE(high.retry());
    ASSERT_AWAITED_SAME(core->taken().size(), 10);
    ASSERT_EQ(core->taken(), (std::vector<float>{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}));
    ASSERT_NIL(low.close());
    ASSERT_NIL(high.close());
    ASSERT_EQ(high.dropped().total(), 0);
    ASSERT_EQ(low.dropped().total(), 0);
    ASSERT_TRUE(this->spool->order().empty());
}

/// @brief it should send its live frames to the Core while its outage waits for the
/// earlier outage of another forwarder, and stream no frame of either outage.
TEST_F(ForwarderSpoolTest, SendsLiveFramesWhileItsOutageWaitsForAnother) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    const auto low_warnings = std::make_shared<Warnings>();
    Forwarder high(
        server,
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "high", .name = "high"})},
        hour_backoff(this->spool)
    );
    const auto low_budget = std::make_shared<Budget>(OutageConfig{}.queue_size);
    Forwarder low(
        server,
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "low", .name = "low"})},
        {.budget = low_budget,
         .warn = record(low_warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1})}
    );
    x::defer::defer release([&server] { server->allow(100000); });
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    for (int i = 1; i <= 3; i++)
        ASSERT_NIL(
            high.write(at(static_cast<float>(i), base + x::telem::MILLISECOND * i))
        );
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    const auto later = base + x::telem::SECOND;
    for (int i = 6; i <= 8; i++)
        ASSERT_NIL(
            low.write(at(static_cast<float>(i), later + x::telem::MILLISECOND * i))
        );
    // Until low stores its frames, its first open can still reach the Core.
    ASSERT_TRUE(
        awaited([&] { return same(low_budget->used(), 0); }, "low_budget->used() == 0")
    );
    server->allow(100000);
    server->restore();
    ASSERT_TRUE(low.retry());
    ASSERT_AWAITED(warned(*low_warnings, TURN_WARNING));
    // The backlog writer closes while it waits, so its claim does not grow over the
    // frames of the other writer.
    ASSERT_AWAITED_SAME(server->open_backlogs.load(), 0);
    ASSERT_NIL(low.write(at(20, x::telem::Timestamp::now())));
    ASSERT_AWAITED_SAME(server->written_values().size(), 1);
    ASSERT_EQ(server->written_values(), std::vector<float>{20});
    ASSERT_TRUE(server->persisted_values().empty());
    // The wait lasts several polls, and it opens no backlog writer while it lasts.
    const auto asked = this->spool->order().checks();
    ASSERT_AWAITED(this->spool->order().checks() >= asked + 3);
    ASSERT_EQ(server->persisted_starts().size(), 1);
    ASSERT_TRUE(high.retry());
    ASSERT_AWAITED_SAME(server->persisted_values().size(), 6);
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{1, 2, 3, 6, 7, 8}));
    ASSERT_NIL(low.close());
    ASSERT_NIL(high.close());
    ASSERT_EQ(low.dropped().total(), 0);
    ASSERT_EQ(high.dropped().total(), 0);
}

/// @brief it should not replay the channels that a forwarder wrote during an outage
/// while another forwarder held them locally, as the Core ignores the channels that a
/// writer does not control. It keeps the other channels of the frame.
TEST_F(ForwarderSpoolTest, DropsTheChannelsAWriterDidNotHoldDuringAnOutage) {
    const auto core = std::make_shared<OrderedCore>();
    const auto high_holds = std::make_shared<std::atomic<bool>>(true);
    Forwarder high(
        core,
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "high", .name = "high"})},
        hour_backoff(this->spool)
    );
    const auto low_budget = std::make_shared<Budget>(OutageConfig{}.queue_size);
    Forwarder low(
        core,
        {.channels = {1, 2},
         .subject = control::testutil::writer_subject({.key = "low", .name = "low"})},
        {.budget = low_budget,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 2}),
         .filter = [high_holds](const x::telem::Frame &fr) {
             x::telem::Frame out;
             for (auto [key, series]: fr)
                 if (key != 1 || !high_holds->load())
                     out.emplace(key, series.shallow_copy());
             return out;
         }}
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    // Before the hand-off, low holds only channel 2.
    ASSERT_NIL(low.write(at(100, base, 2)));
    ASSERT_NIL(low.write(at(101, base + x::telem::MILLISECOND)));
    for (int i = 1; i <= 3; i++)
        ASSERT_NIL(high.write(
            at(static_cast<float>(i), base + x::telem::MILLISECOND * (10 + i))
        ));
    ASSERT_NIL(high.set_authority({.keys = {}, .authorities = {0}}));
    *high_holds = false;
    // Only the spooled frames of high mark channel 1 before low's later frames.
    auto &order = this->spool->order();
    const auto probe = order.owner();
    ASSERT_TRUE(awaited(
        [&] { return order.blocked(probe, {1}, base + x::telem::MILLISECOND * 12); },
        "order.blocked(probe, {1}, base + x::telem::MILLISECOND * 12)"
    ));
    const auto later = x::telem::Timestamp::now();
    for (int i = 6; i <= 8; i++)
        ASSERT_NIL(
            low.write(at(static_cast<float>(i), later + x::telem::MILLISECOND * i))
        );
    // Until low stores its frames, its first open can still reach the Core.
    ASSERT_TRUE(
        awaited([&] { return same(low_budget->used(), 0); }, "low_budget->used() == 0")
    );
    core->down = false;
    high.retry();
    low.retry();
    ASSERT_AWAITED_SAME(core->taken().size(), 6);
    ASSERT_NIL(low.close());
    ASSERT_NIL(high.close());
    ASSERT_EQ(core->taken(), (std::vector<float>{1, 2, 3, 6, 7, 8}));
    ASSERT_EQ(core->taken_others(), (std::vector<float>{100}));
    ASSERT_EQ(high.dropped().total(), 0);
    ASSERT_EQ(low.dropped().total(), 0);
}

/// @brief opens a forwarder named high that spools the values 1 to 5 from base and
/// stops at once, so the drainer gets its segment, and a forwarder named low that
/// spools the values 6 to 10 from later. Returns low and the keys of the segments of
/// high.
struct StoppedBeforeOutage {
    std::vector<std::uint64_t> shared;
    std::unique_ptr<Forwarder> low;
};

StoppedBeforeOutage stop_before_outage(
    const std::shared_ptr<::driver::pipeline::WriterFactory> &core,
    const std::shared_ptr<spool::Spool> &spool,
    ForwarderConfig low_cfg
) {
    StoppedBeforeOutage out;
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    {
        Forwarder high(
            core,
            {.channels = {1},
             .subject = control::testutil::writer_subject(
                 {.key = "high", .name = "high"}
             )},
            {.drain_timeout = x::telem::TimeSpan(0),
             .breaker = {.base_interval = x::telem::HOUR},
             .spool = spool,
             .segment_header = header_of({1})}
        );
        for (int i = 1; i <= 5; i++)
            EXPECT_NIL(
                high.write(at(static_cast<float>(i), base + x::telem::MILLISECOND * i))
            );
        static_cast<void>(high.close());
    }
    out.shared = spool->segments();
    low_cfg.breaker = {.base_interval = x::telem::HOUR};
    low_cfg.spool = spool;
    low_cfg.segment_header = header_of({1});
    out.low = std::make_unique<Forwarder>(
        core,
        synnax::framer::WriterConfig{
            .channels = {1},
            .subject = control::testutil::writer_subject({.key = "low", .name = "low"})
        },
        low_cfg
    );
    const auto later = x::telem::Timestamp::now();
    for (int i = 6; i <= 10; i++)
        EXPECT_NIL(
            out.low->write(at(static_cast<float>(i), later + x::telem::MILLISECOND * i))
        );
    return out;
}

/// @brief it should send its outage only after the drainer sends the earlier frames of
/// a stopped forwarder on its channels, so its claim leaves those frames free.
TEST_F(ForwarderSpoolTest, WaitsForTheDrainerToSendTheSegmentOfAStoppedForwarder) {
    const auto core = std::make_shared<OrderedCore>();
    const auto warnings = std::make_shared<Warnings>();
    auto [shared, low] = stop_before_outage(
        core,
        this->spool,
        {.warn = record(warnings)}
    );
    ASSERT_FALSE(shared.empty());
    // Until low stores its frames, its first open can still reach the Core.
    ASSERT_TRUE(awaited(
        [&] { return this->spool->order().first_forwarder({1}).has_value(); },
        "this->spool->order().first_forwarder({1}).has_value()"
    ));
    core->down = false;
    ASSERT_TRUE(low->retry());
    ASSERT_AWAITED(warned(*warnings, TURN_WARNING));
    ASSERT_TRUE(core->taken().empty());
    {
        const auto drainer = ASSERT_NIL_P(core->open_writer({}, nullptr));
        for (const auto key: shared) {
            auto reader = ASSERT_NIL_P(this->spool->open_shared_reader(key));
            while (true) {
                auto fr = ASSERT_NIL_P(reader->read());
                if (!fr) break;
                ASSERT_NIL(drainer->write(*fr));
            }
            reader.reset();
            ASSERT_NIL(this->spool->remove(key));
        }
        ASSERT_NIL(drainer->commit());
    }
    ASSERT_AWAITED_SAME(core->taken().size(), 10);
    ASSERT_EQ(core->taken(), (std::vector<float>{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}));
    ASSERT_NIL(low->close());
    ASSERT_EQ(low->dropped().total(), 0);
}

/// @brief it should stop waiting for the drainer once the drainer keeps its mark for
/// held_wait, as when it cannot send that segment, and send its outage.
TEST_F(ForwarderSpoolTest, StopsWaitingForADrainerThatDoesNotMove) {
    const auto core = std::make_shared<OrderedCore>();
    const auto clock = std::make_shared<TestClock>();
    const auto warnings = std::make_shared<Warnings>();
    auto [shared, low] = stop_before_outage(
        core,
        this->spool,
        {.held_wait = x::telem::MINUTE, .warn = record(warnings), .clock = [clock] {
             return clock->now();
         }}
    );
    ASSERT_FALSE(shared.empty());
    ASSERT_TRUE(awaited(
        [&] { return this->spool->order().first_forwarder({1}).has_value(); },
        "this->spool->order().first_forwarder({1}).has_value()"
    ));
    core->down = false;
    ASSERT_TRUE(low->retry());
    ASSERT_AWAITED(warned(*warnings, TURN_WARNING));
    // Each poll of the wait checks the order twice, so the first poll is done.
    const auto checks = this->spool->order().checks();
    ASSERT_AWAITED_AT_LEAST(this->spool->order().checks(), checks + 3);
    clock->advance(std::chrono::seconds(59));
    ASSERT_TRUE(core->taken().empty());
    clock->advance(std::chrono::seconds(1));
    ASSERT_AWAITED_SAME(core->taken().size(), 5);
    ASSERT_EQ(core->taken(), (std::vector<float>{6, 7, 8, 9, 10}));
    for (const auto key: shared)
        ASSERT_TRUE(std::ranges::contains(this->spool->segments(), key));
    ASSERT_NIL(low->close());
    ASSERT_EQ(low->dropped().total(), 0);
}

/// @brief it should send a replay that the Core refuses again frame by frame, drop and
/// count only the refused frame, show the refusal on the task status, and send the
/// valid frames in order before newer ones.
TEST_F(ForwarderSpoolTest, SkipsTheFrameOfAReplayThatTheCoreRefuses) {
    const auto core = std::make_shared<OrderedCore>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        core,
        {.channels = {1}, .subject = TASK},
        hour_backoff(this->spool, record(warnings))
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    for (int i = 1; i <= 5; i++)
        ASSERT_NIL(
            forwarder.write(at(static_cast<float>(i), base + x::telem::MILLISECOND * i))
        );
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    core->hold(base + x::telem::MILLISECOND * 2);
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(core->taken().size(), 4);
    ASSERT_NIL(forwarder.write(at(6, x::telem::Timestamp::now() + x::telem::SECOND)));
    ASSERT_AWAITED_SAME(core->taken().size(), 5);
    ASSERT_EQ(core->taken(), (std::vector<float>{2, 3, 4, 5, 6}));
    ASSERT_EQ(forwarder.dropped().refused, 1);
    ASSERT_EQ(forwarder.dropped().total(), 1);
    // The refusal shows with the drop count, so the status does not hide the loss.
    ASSERT_AWAITED(warned(
        *warnings,
        "The Core refused frames",
        "Dropped 1 frame because the Core refused"
    ));
    ASSERT_NIL(forwarder.close());
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should skip the spooled frames in the stored range of a refused frame
/// with one reopen, not one reopen for each frame.
TEST_F(ForwarderSpoolTest, SkipsTheRefusedFramesOfAStoredRangeWithOneReopen) {
    const auto core = std::make_shared<OrderedCore>();
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    const auto held = base + x::telem::MILLISECOND * 20;
    auto reads = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        core,
        {.channels = {1}, .subject = TASK},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1}),
         .read_stored =
             [reads, held](
                 const std::vector<std::uint32_t> &,
                 x::telem::Timestamp t,
                 const std::shared_ptr<freighter::Canceler> &
             ) -> std::pair<std::optional<x::telem::TimeRange>, x::errors::Error> {
             ++*reads;
             return {x::telem::TimeRange{t, held}, x::errors::NIL};
         }}
    );
    for (int i = 1; i <= 25; i++)
        ASSERT_NIL(
            forwarder.write(at(static_cast<float>(i), base + x::telem::MILLISECOND * i))
        );
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    core->hold(held);
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(core->taken().size(), 6);
    ASSERT_EQ(core->taken(), (std::vector<float>{20, 21, 22, 23, 24, 25}));
    ASSERT_EQ(forwarder.dropped().refused, 19);
    ASSERT_EQ(reads->load(), 1);
    // The live open, and the backlog opens: the first, the one after the refused
    // batch, and the one after the skip.
    ASSERT_EQ(core->opens.load(), 4);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should skip the refused time group of the later frames in the stored
/// range of that group with a few reopens, not two for each frame of several groups.
TEST_F(ForwarderSpoolTest, SkipsARefusedGroupOfAStoredRangeWithFewReopens) {
    const auto core = std::make_shared<OrderedCore>();
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    const auto held = base + x::telem::MILLISECOND * 15;
    auto reads = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        core,
        {.channels = {1, 2}, .subject = TASK},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 2}),
         .read_stored =
             [reads, held](
                 const std::vector<std::uint32_t> &,
                 x::telem::Timestamp t,
                 const std::shared_ptr<freighter::Canceler> &
             ) -> std::pair<std::optional<x::telem::TimeRange>, x::errors::Error> {
             ++*reads;
             return {x::telem::TimeRange{t, held}, x::errors::NIL};
         }}
    );
    constexpr int frames = 20;
    for (int i = 1; i <= frames; i++)
        ASSERT_NIL(forwarder.write(
            at(static_cast<float>(i), base + x::telem::MILLISECOND * i, 2)
        ));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    core->hold(held);
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(core->taken_others().size(), frames);
    ASSERT_AWAITED_SAME(core->taken().size(), 6);
    ASSERT_EQ(core->taken(), (std::vector<float>{15, 16, 17, 18, 19, 20}));
    ASSERT_EQ(forwarder.dropped().refused, 14);
    ASSERT_LE(core->opens.load(), 6);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should send the samples of a refused time group that come after its
/// stored range, when another group of the same frame starts in that range.
TEST_F(ForwarderSpoolTest, SendsARefusedGroupPastItsStoredRange) {
    const auto core = std::make_shared<OrderedCore>();
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    const auto held = base + x::telem::MILLISECOND * 15;
    Forwarder forwarder(
        core,
        {.channels = {1, 2}, .subject = TASK},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 2}),
         .read_stored =
             [held](
                 const std::vector<std::uint32_t> &,
                 x::telem::Timestamp t,
                 const std::shared_ptr<freighter::Canceler> &
             ) -> std::pair<std::optional<x::telem::TimeRange>, x::errors::Error> {
             return {x::telem::TimeRange{t, held}, x::errors::NIL};
         }}
    );
    constexpr int frames = 20;
    for (int i = 1; i <= frames; i++) {
        // Channel 2 runs 3 ms before channel 1, so it starts in the stored range of
        // channel 1 for frames 15 to 17.
        auto fr = at(static_cast<float>(i), base + x::telem::MILLISECOND * i);
        auto other = x::telem::Series(static_cast<float>(i));
        const auto t = base + x::telem::MILLISECOND * (i - 3);
        other.time_range = {t, t + x::telem::TimeSpan(1)};
        fr.emplace(2, std::move(other));
        ASSERT_NIL(forwarder.write(std::move(fr)));
    }
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    core->hold(held);
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(core->taken_others().size(), frames);
    ASSERT_AWAITED_SAME(core->taken().size(), 6);
    ASSERT_EQ(core->taken(), (std::vector<float>{15, 16, 17, 18, 19, 20}));
    ASSERT_EQ(forwarder.dropped().refused, 14);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should read the stored range of a refused group from a channel that the
/// frame holds, not from one that the authority filter dropped, which another writer
/// can store.
TEST_F(ForwarderSpoolTest, ReadsTheStoredRangeOfAChannelThatTheFrameHolds) {
    const auto core = std::make_shared<OrderedCore>();
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    const auto held = base + x::telem::MILLISECOND * 3;
    const auto reads = std::make_shared<std::vector<std::vector<std::uint32_t>>>();
    Forwarder forwarder(
        core,
        {.channels = {2, 1}, .subject = TASK},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = fixed_header({
             .cluster = x::uuid::create(),
             .channels = {2, 1},
             .data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T},
             .time_groups = {{2, 1}},
         }),
         .read_stored =
             [reads, held](
                 const std::vector<std::uint32_t> &channels,
                 x::telem::Timestamp t,
                 const std::shared_ptr<freighter::Canceler> &
             ) -> std::pair<std::optional<x::telem::TimeRange>, x::errors::Error> {
             reads->push_back(channels);
             return {x::telem::TimeRange{t, held}, x::errors::NIL};
         },
         .filter = drop_second()}
    );
    for (int i = 1; i <= 5; i++)
        ASSERT_NIL(forwarder.write(
            at(static_cast<float>(i), base + x::telem::MILLISECOND * i, 2)
        ));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    core->hold(held);
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(core->taken().size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(core->taken(), (std::vector<float>{3, 4, 5}));
    ASSERT_EQ(*reads, (std::vector<std::vector<std::uint32_t>>{{1}}));
}

/// @brief it should skip one refused frame for each reopen when the read of the
/// stored range fails.
TEST_F(ForwarderSpoolTest, SkipsRefusedFramesOneByOneWhenTheStoredReadFails) {
    const auto core = std::make_shared<OrderedCore>();
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    Forwarder forwarder(
        core,
        {.channels = {1}, .subject = TASK},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1}),
         .read_stored = [](const std::vector<std::uint32_t> &,
                           x::telem::Timestamp,
                           const std::shared_ptr<freighter::Canceler> &)
             -> std::pair<std::optional<x::telem::TimeRange>, x::errors::Error> {
             return {std::nullopt, freighter::UNREACHABLE};
         }}
    );
    for (int i = 1; i <= 5; i++)
        ASSERT_NIL(
            forwarder.write(at(static_cast<float>(i), base + x::telem::MILLISECOND * i))
        );
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    core->hold(base + x::telem::MILLISECOND * 3);
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(core->taken().size(), 3);
    ASSERT_EQ(core->taken(), (std::vector<float>{3, 4, 5}));
    ASSERT_EQ(forwarder.dropped().refused, 2);
    ASSERT_GE(core->opens.load(), 4);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should send a refused replayed frame of several time groups again one
/// group at a time, and drop only the groups that the Core refuses.
TEST_F(ForwarderSpoolTest, KeepsTheValidTimeGroupsOfARefusedFrame) {
    const auto core = std::make_shared<OrderedCore>();
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    Forwarder forwarder(
        core,
        {.channels = {1, 2}, .subject = TASK},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 2})}
    );
    for (int i = 1; i <= 3; i++)
        ASSERT_NIL(forwarder.write(
            at(static_cast<float>(i), base + x::telem::MILLISECOND * i, 2)
        ));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    core->hold(base + x::telem::MILLISECOND * 2);
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(core->taken_others().size(), 3);
    ASSERT_EQ(core->taken_others(), (std::vector<float>{1, 2, 3}));
    ASSERT_EQ(core->taken(), (std::vector<float>{2, 3}));
    ASSERT_EQ(forwarder.dropped().refused, 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should wait for a time group of a refused frame that another writer
/// holds, and send it once the hold ends, instead of dropping it as refused.
TEST_F(ForwarderSpoolTest, WaitsForAHeldTimeGroupOfARefusedFrame) {
    const auto core = std::make_shared<OrderedCore>();
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    const auto budget = std::make_shared<Budget>(OutageConfig{}.queue_size);
    Forwarder forwarder(
        core,
        {.channels = {1, 2}, .subject = TASK},
        {.budget = budget,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = header_of({1, 2})}
    );
    for (int i = 1; i <= 3; i++)
        ASSERT_NIL(forwarder.write(
            at(static_cast<float>(i), base + x::telem::MILLISECOND * i, 2)
        ));
    // A frame that is still in the queue when the Core is back goes live, out of order.
    ASSERT_TRUE(
        awaited([&] { return same(budget->used(), 0); }, "budget->used() == 0")
    );
    core->hold(base + x::telem::MILLISECOND * 2);
    core->held_other_commits = 1;
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_AWAITED_SAME(core->taken().size(), 2);
    ASSERT_AWAITED_SAME(core->held_other_commits.load(), 0);
    ASSERT_AWAITED_SAME(core->taken_others().size(), 3);
    ASSERT_EQ(core->taken_others(), (std::vector<float>{1, 2, 3}));
    ASSERT_EQ(core->taken(), (std::vector<float>{2, 3}));
    ASSERT_EQ(forwarder.dropped().refused, 1);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should keep the marks of a replayed segment at its first frame that the
/// Core has not confirmed, when the Core goes away before a commit.
TEST_F(ForwarderSpoolTest, KeepsTheMarksOfUnconfirmedReplayedFrames) {
    const auto core = std::make_shared<OrderedCore>();
    auto closes = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        core,
        {.channels = {1}},
        {.commit_interval = x::telem::HOUR,
         .on_close = [closes] { ++*closes; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1})}
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(
            at(static_cast<float>(i), base + x::telem::MILLISECOND * (10 * i))
        ));
    auto &order = this->spool->order();
    const auto probe = order.owner();
    const auto between = base + x::telem::MILLISECOND * 5;
    ASSERT_TRUE(awaited(
        [&] { return order.blocked(probe, {1}, between); },
        "order.blocked(probe, {1}, between)"
    ));
    core->writes_left = 1;
    core->down = false;
    forwarder.retry();
    // A retry before the failed writer closes does nothing.
    ASSERT_AWAITED_SAME(closes->load(), 2);
    EXPECT_TRUE(order.blocked(probe, {1}, between));
    core->writes_left = -1;
    core->down = false;
    forwarder.retry();
    ASSERT_AWAITED_SAME(core->taken().size(), 4);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should send the outage frames of two forwarders whose times interleave on
/// one channel in time order, so neither waits for the other forever.
TEST_F(ForwarderSpoolTest, SendsInterleavedOutagesInTimeOrder) {
    const auto core = std::make_shared<OrderedCore>();
    Forwarder a(
        core,
        {.channels = {1, 3},
         .subject = control::testutil::writer_subject({.key = "a", .name = "a"})},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 3})}
    );
    Forwarder b(
        core,
        {.channels = {1, 2},
         .subject = control::testutil::writer_subject({.key = "b", .name = "b"})},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 2})}
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    for (int i = 1; i <= 6; i++) {
        const auto time = base + x::telem::MILLISECOND * i;
        auto &forwarder = i % 2 == 1 ? a : b;
        // The last frame of each one marks its other channel once it is spooled.
        if (i >= 5)
            ASSERT_NIL(
                forwarder.write(at(static_cast<float>(i), time, i == 5 ? 3 : 2))
            );
        else
            ASSERT_NIL(forwarder.write(at(static_cast<float>(i), time)));
    }
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 2) && marked(*this->spool, 3); },
        "the spool to mark channels 2 and 3"
    ));
    core->down = false;
    a.retry();
    b.retry();
    ASSERT_AWAITED_SAME(core->taken().size(), 6);
    ASSERT_EQ(core->taken(), (std::vector<float>{1, 2, 3, 4, 5, 6}));
    ASSERT_NIL(a.close());
    ASSERT_NIL(b.close());
    ASSERT_TRUE(this->spool->order().empty());
}

/// @brief it should open a forwarder whose queued frame comes before the marks of
/// another forwarder, even with no mark of its own, so it spools the frame.
TEST_F(ForwarderSpoolTest, OpensWithAQueuedFrameBeforeTheMarksOfAnother) {
    const auto core = std::make_shared<OrderedCore>();
    Forwarder b(
        core,
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "b", .name = "b"})},
        hour_backoff(this->spool)
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    ASSERT_NIL(b.write(at(2, base + x::telem::MILLISECOND * 2)));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    // The claim of A waits for its frame, so the frame is in its queue at the open.
    auto written = std::make_shared<std::atomic<bool>>(false);
    Forwarder a(
        core,
        {.channels = {1, 2},
         .subject = control::testutil::writer_subject({.key = "a", .name = "a"})},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = [written, header = header_of({1, 2})] {
             written->wait(false);
             return header();
         }}
    );
    ASSERT_NIL(a.write(at(1, base + x::telem::MILLISECOND, 2)));
    written->store(true);
    written->notify_all();
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 2); },
        "the spool to mark channel 2"
    ));
    core->down = false;
    a.retry();
    b.retry();
    ASSERT_AWAITED_SAME(core->taken().size(), 2);
    ASSERT_EQ(core->taken(), (std::vector<float>{1, 2}));
    ASSERT_NIL(a.close());
    ASSERT_NIL(b.close());
}

/// @brief it should end opened() of a forwarder that waits for the marks of another
/// forwarder before its first open, so the task can close it.
TEST_F(ForwarderSpoolTest, EndsTheFirstOpenWhileItWaitsForTheMarksOfAnother) {
    const auto core = std::make_shared<OrderedCore>();
    Forwarder a(
        core,
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "a", .name = "a"})},
        hour_backoff(this->spool)
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    ASSERT_NIL(a.write(at(1, base)));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    // A stays in its backoff, so its mark blocks B on channel 1.
    core->down = false;
    Forwarder b(
        core,
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "b", .name = "b"})},
        hour_backoff(this->spool)
    );
    auto opened = std::async(std::launch::async, [&b] { return b.opened(); });
    ASSERT_AWAITED(
        opened.wait_for(std::chrono::seconds(0)) == std::future_status::ready
    );
    ASSERT_NIL(opened.get());
    ASSERT_NIL(b.close());
    ASSERT_NIL(a.close());
}

/// @brief it should open a forwarder whose earliest frame comes before the marks of
/// another forwarder on a channel that it has not written, so neither waits for good.
TEST_F(ForwarderSpoolTest, OpensBeforeLaterMarksOnAnUnwrittenChannel) {
    const auto core = std::make_shared<OrderedCore>();
    Forwarder a(
        core,
        {.channels = {1, 2},
         .subject = control::testutil::writer_subject({.key = "a", .name = "a"})},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 2})}
    );
    Forwarder b(
        core,
        {.channels = {1, 2},
         .subject = control::testutil::writer_subject({.key = "b", .name = "b"})},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 2})}
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    ASSERT_NIL(a.write(at(1, base + x::telem::MILLISECOND)));
    ASSERT_NIL(a.write(at(3, base + x::telem::MILLISECOND * 3)));
    x::telem::Frame other;
    auto series = x::telem::Series(5.0f);
    series.time_range = {
        base + x::telem::MILLISECOND * 5,
        base + x::telem::MILLISECOND * 6,
    };
    other.emplace(2, std::move(series));
    ASSERT_NIL(a.write(other));
    // B writes only channel 1. The spool gives the owners in order, so A is the
    // first, and only B's mark blocks A on channel 1 before A's second frame.
    ASSERT_NIL(b.write(at(2, base + x::telem::MILLISECOND * 2)));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 2); },
        "the spool to mark channel 2"
    ));
    constexpr spool::Order::Owner first_owner = 1;
    ASSERT_TRUE(awaited(
        [&] {
            return this->spool->order()
                .blocked(first_owner, {1}, base + x::telem::MILLISECOND * 3);
        },
        "this->spool->order().blocked(first_owner, {1}, base + x::telem::MILLISECOND * 3)"
    ));
    core->down = false;
    a.retry();
    b.retry();
    ASSERT_AWAITED_SAME(core->taken().size(), 3);
    ASSERT_EQ(core->taken(), (std::vector<float>{1, 2, 3}));
    ASSERT_NIL(a.close());
    ASSERT_NIL(b.close());
}

/// @brief it should not hold the live frames of an open writer for the drainer, since
/// live frames never wait for marks.
TEST_F(ForwarderSpoolTest, SendsPastTheDrainerWhileOpen) {
    const auto core = std::make_shared<OrderedCore>();
    core->down = false;
    Forwarder open(
        core,
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "open", .name = "open"})},
        {.spool = this->spool, .segment_header = header_of({1})}
    );
    ASSERT_NIL(open.opened());
    ASSERT_NIL(open.write(at(1, x::telem::Timestamp::now())));
    ASSERT_AWAITED_SAME(core->taken().size(), 1);
    {
        const auto unreachable = std::make_shared<OrderedCore>();
        Forwarder stopped(
            unreachable,
            {.channels = {1},
             .subject = control::testutil::writer_subject(
                 {.key = "stopped", .name = "stopped"}
             )},
            {.drain_timeout = x::telem::TimeSpan(0),
             .breaker = {.base_interval = x::telem::HOUR},
             .spool = this->spool,
             .segment_header = header_of({1})}
        );
        ASSERT_NIL(stopped.write(at(9, x::telem::Timestamp::now() - x::telem::SECOND)));
        static_cast<void>(stopped.close());
    }
    ASSERT_FALSE(this->spool->segments().empty());
    ASSERT_NIL(open.write(at(2, x::telem::Timestamp::now())));
    ASSERT_AWAITED_SAME(core->taken().size(), 2);
    ASSERT_EQ(core->taken(), (std::vector<float>{1, 2}));
    ASSERT_NIL(open.close());
}

/// @brief a Core that gives channel 1 to the open writer with the highest authority,
/// or to the first to open on a tie, and leaves out the channel 1 frames of any other
/// writer, as a Core does when a writer does not fail on an unauthorized write.
class ControlCore final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    std::uint64_t next_open = 0;
    /// @brief the number of drop() calls, which end the streams of earlier writers.
    std::uint64_t drops = 0;
    std::vector<float> values;
    std::vector<float> left_out;
    /// @brief the start of the last frame that the Core took, as for a shared channel.
    x::telem::Timestamp last{0};
    /// @brief the start of each frame that the Core took.
    std::set<x::telem::Timestamp> starts;

    class Writer;
    std::vector<Writer *> open;

    class Writer final : public ::driver::pipeline::Writer {
        ControlCore &core;

    public:
        const std::uint64_t opened;
        const std::uint64_t drop;
        x::control::Authority authority;
        /// @brief true for a synnax::framer::PersistOnly writer of an earlier time
        /// range than the live writers, which holds that range alone.
        const bool backlog;
        bool closed = false;
        /// @brief the refusal that ended the stream, if any.
        x::errors::Error refusal;

        Writer(
            ControlCore &core,
            const std::uint64_t opened,
            const std::uint64_t drop,
            const x::control::Authority authority,
            const bool backlog
        ):
            core(core),
            opened(opened),
            drop(drop),
            authority(authority),
            backlog(backlog) {}

        ~Writer() override {
            std::lock_guard lock(this->core.mu);
            std::erase(this->core.open, this);
        }

        [[nodiscard]] bool ended() const {
            return this->core.down || this->core.drops != this->drop || this->refusal;
        }

        x::errors::Error write(const x::telem::Frame &fr) override {
            std::lock_guard lock(this->core.mu);
            if (this->ended()) return freighter::UNREACHABLE;
            for (size_t i = 0; i < fr.size(); i++) {
                if (fr.channels->at(i) != 1) continue;
                const auto value = fr.series->at(i).at<float>(0);
                if (!this->backlog && this->core.controller() != this) {
                    this->core.left_out.push_back(value);
                    continue;
                }
                const auto start = fr.series->at(i).time_range.start;
                // As on the Core, a frame at a time that it stores is an overlap.
                if (this->core.starts.contains(start)) {
                    this->refusal = x::errors::Error(x::errors::OVERLAP, "");
                    this->core.cv.notify_all();
                    return this->refusal;
                }
                // As on the Core, a frame older than the last one on the channel ends
                // the stream.
                if (start < this->core.last) {
                    this->refusal = x::errors::Error(
                        x::errors::VALIDATION,
                        "time out of order"
                    );
                    this->core.cv.notify_all();
                    return this->refusal;
                }
                this->core.last = start;
                this->core.starts.insert(start);
                this->core.values.push_back(value);
            }
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error
        set_authority(const ::driver::pipeline::Authorities &auth) override {
            std::lock_guard lock(this->core.mu);
            if (this->ended()) return freighter::UNREACHABLE;
            this->authority = auth.authorities.at(0);
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error commit() override {
            std::lock_guard lock(this->core.mu);
            if (this->ended()) return freighter::UNREACHABLE;
            return x::errors::NIL;
        }

        [[nodiscard]] bool wait() override {
            std::unique_lock lock(this->core.mu);
            this->core.cv.wait(lock, [this] { return this->ended() || this->closed; });
            return !this->closed;
        }

        x::errors::Error close() override {
            bool ended = false;
            {
                std::lock_guard lock(this->core.mu);
                this->closed = true;
                ended = this->ended();
            }
            this->core.cv.notify_all();
            // As with the client, close returns why the stream ended.
            if (this->refusal) return this->refusal;
            return ended ? freighter::UNREACHABLE : x::errors::NIL;
        }
    };

    /// @returns the writer that holds channel 1. Requires mu.
    Writer *controller() {
        Writer *best = nullptr;
        for (auto *w: this->open) {
            if (w->backlog) continue;
            if (best == nullptr || w->authority > best->authority ||
                (w->authority == best->authority && w->opened < best->opened))
                best = w;
        }
        return best;
    }

public:
    /// @brief true while each open fails as unreachable, and the streams of open
    /// writers end.
    std::atomic<bool> down = false;

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        std::lock_guard lock(this->mu);
        if (this->down) return {nullptr, freighter::UNREACHABLE};
        if (config.mode == synnax::framer::PersistOnly &&
            this->starts.contains(config.start))
            return {nullptr, x::errors::Error(x::errors::OVERLAP, "")};
        const auto authority = config.authorities.empty() ? x::control::Authority(0)
                                                          : config.authorities.at(0);
        auto w = std::make_unique<Writer>(
            *this,
            this->next_open++,
            this->drops,
            authority,
            config.mode == synnax::framer::PersistOnly
        );
        this->open.push_back(w.get());
        return {std::move(w), x::errors::NIL};
    }

    /// @brief ends the stream of each open writer, and fails opens until up().
    void lose() {
        {
            std::lock_guard lock(this->mu);
            this->down = true;
            this->drops++;
        }
        this->cv.notify_all();
    }

    /// @brief takes opens again.
    void up() {
        std::lock_guard lock(this->mu);
        this->down = false;
    }

    /// @returns the channel 1 values that the Core took, in order.
    std::vector<float> taken() {
        std::lock_guard lock(this->mu);
        return this->values;
    }

    /// @returns the channel 1 values that the Core left out for lack of control.
    std::vector<float> uncontrolled() {
        std::lock_guard lock(this->mu);
        return this->left_out;
    }
};

/// @brief opens the writers of core and counts the frames that they write. While
/// down, each open fails as unreachable.
class CountingFactory final : public ::driver::pipeline::WriterFactory {
    std::shared_ptr<::driver::pipeline::WriterFactory> core;

    class Writer final : public ::driver::pipeline::Writer {
        std::unique_ptr<::driver::pipeline::Writer> inner;
        std::atomic<size_t> &writes;

    public:
        Writer(
            std::unique_ptr<::driver::pipeline::Writer> inner,
            std::atomic<size_t> &writes
        ):
            inner(std::move(inner)), writes(writes) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            const auto err = this->inner->write(fr);
            ++this->writes;
            return err;
        }

        [[nodiscard]] x::errors::Error
        set_authority(const ::driver::pipeline::Authorities &auth) override {
            return this->inner->set_authority(auth);
        }

        [[nodiscard]] x::errors::Error commit() override {
            return this->inner->commit();
        }

        [[nodiscard]] bool wait() override { return this->inner->wait(); }

        x::errors::Error close() override { return this->inner->close(); }
    };

public:
    std::atomic<size_t> writes = 0;
    std::atomic<bool> down = false;

    explicit CountingFactory(std::shared_ptr<::driver::pipeline::WriterFactory> core):
        core(std::move(core)) {}

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        if (this->down) return {nullptr, freighter::UNREACHABLE};
        auto [w, err] = this->core->open_writer(config, canceler);
        if (err) return {nullptr, err};
        return {std::make_unique<Writer>(std::move(w), this->writes), x::errors::NIL};
    }
};

/// @brief it should send a live frame while another forwarder in its backoff has
/// earlier marks only on a channel that the task does not hold.
TEST_F(ForwarderSpoolTest, SendsALiveFrameWithoutWaitingForMarksOfAChannelItLacks) {
    const auto server = std::make_shared<CountingFactory>(
        std::make_shared<ControlCore>()
    );
    Forwarder b(
        server,
        {.channels = {1, 2},
         .subject = control::testutil::writer_subject({.key = "b", .name = "b"})},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1, 2})}
    );
    ASSERT_NIL(b.opened());
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    Forwarder a(
        factory(std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)),
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "a", .name = "a"})},
        hour_backoff(this->spool)
    );
    ASSERT_NIL(a.write(at(1, base)));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    const auto now = x::telem::Timestamp::now();
    // The task holds channel 2 but not channel 1.
    x::telem::Frame kept;
    auto series = x::telem::Series(5.0F);
    series.time_range = {now, now + x::telem::TimeSpan(1)};
    kept.emplace(2, std::move(series));
    ASSERT_NIL(b.write(
        at(5, now, 2),
        ::driver::control::Routed{.checked = true, .kept = std::move(kept)}
    ));
    ASSERT_AWAITED_SAME(server->writes.load(), 1);
    ASSERT_NIL(b.close());
    static_cast<void>(a.close());
}

/// @brief it should deliver the frames of a task that took a channel from a lower
/// authority task during an outage, whichever of the two opens first after it.
TEST_F(ForwarderSpoolTest, DeliversTheFramesOfATakerAfterAnOutage) {
    const auto core = std::make_shared<ControlCore>();
    const auto high_holds = std::make_shared<std::atomic<bool>>(false);
    Forwarder low(
        core,
        taker("low", 100),
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1}),
         .filter = [high_holds](const x::telem::Frame &fr) {
             return high_holds->load() ? x::telem::Frame() : fr.shallow_copy();
         }}
    );
    Forwarder high(core, taker("high", 0), hour_backoff(this->spool));
    ASSERT_NIL(low.opened());
    ASSERT_NIL(high.opened());
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    ASSERT_NIL(low.write(at(0, base)));
    ASSERT_AWAITED_SAME(core->taken().size(), 1);
    core->lose();
    ASSERT_NIL(high.set_authority({.keys = {}, .authorities = {200}}));
    *high_holds = true;
    for (int i = 2; i <= 4; i++)
        ASSERT_NIL(high.write(at(1, base + x::telem::MILLISECOND * i)));
    ASSERT_NIL(low.write(at(0, base + x::telem::MILLISECOND * 5)));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    core->up();
    low.retry();
    high.retry();
    ASSERT_AWAITED_SAME(core->taken().size(), 4);
    ASSERT_NIL(low.close());
    ASSERT_NIL(high.close());
    ASSERT_EQ(core->taken(), (std::vector<float>{0, 1, 1, 1}));
    ASSERT_TRUE(core->uncontrolled().empty());
}

/// @brief it should deliver the frames of a task that took a channel during an
/// outage when the Core goes away again while the task waits for its turn.
TEST_F(ForwarderSpoolTest, DeliversTheFramesOfATakerAfterASecondOutage) {
    const auto core = std::make_shared<ControlCore>();
    const auto high_warnings = std::make_shared<Warnings>();
    const auto high_holds = std::make_shared<std::atomic<bool>>(false);
    Forwarder low(
        core,
        taker("low", 100),
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1}),
         .filter = [high_holds](const x::telem::Frame &fr) {
             return high_holds->load() ? x::telem::Frame() : fr.shallow_copy();
         }}
    );
    Forwarder high(
        core,
        taker("high", 0),
        hour_backoff(this->spool, record(high_warnings))
    );
    ASSERT_NIL(low.opened());
    ASSERT_NIL(high.opened());
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    core->lose();
    ASSERT_NIL(low.write(at(0, base)));
    // Once low spools a frame, it knows that the Core is gone, so its next write keeps
    // the frame for the outage before high takes the channel.
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    ASSERT_NIL(low.write(at(0, base + x::telem::MILLISECOND)));
    ASSERT_NIL(high.set_authority({.keys = {}, .authorities = {200}}));
    *high_holds = true;
    for (int i = 2; i <= 4; i++)
        ASSERT_NIL(high.write(at(1, base + x::telem::MILLISECOND * i)));
    // The backoff of high spools its frames in a segment of its own, so they are
    // outage frames that wait for their turn, not live frames.
    const auto segment_files = [this] {
        return std::ranges::count_if(
            std::filesystem::directory_iterator(this->dir),
            [](const auto &entry) { return entry.path().extension() == ".seg"; }
        );
    };
    ASSERT_TRUE(
        awaited([&] { return same(segment_files(), 2); }, "segment_files() == 2")
    );
    // high comes back first and waits for the earlier frames of low, then the Core
    // goes away again.
    core->up();
    high.retry();
    ASSERT_AWAITED(warned(*high_warnings, TURN_WARNING));
    core->lose();
    core->up();
    low.retry();
    // A retry before high sees the loss of its writer does nothing.
    const auto taken = [&] {
        static_cast<void>(high.retry());
        return core->taken().size();
    };
    ASSERT_AWAITED_SAME(taken(), 5);
    ASSERT_NIL(low.close());
    ASSERT_NIL(high.close());
    ASSERT_EQ(core->taken(), (std::vector<float>{0, 0, 1, 1, 1}));
    ASSERT_TRUE(core->uncontrolled().empty());
}

/// @brief it should stop when the Core refuses the open of its writer as not valid,
/// with no reopen.
TEST_F(ForwarderSpoolTest, StopsWhenTheCoreRefusesTheOpen) {
    const auto server = factory({x::errors::VALIDATION});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_AWAITED(forwarder.write(frame(1)).matches(x::errors::VALIDATION));
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::VALIDATION);
    ASSERT_EQ(server->writer_opens.load(), 1);
}

/// @brief opens writers that refuse each frame as not valid, however many open.
class RefusingFactory final : public ::driver::pipeline::WriterFactory {
    class Writer final : public ::driver::pipeline::Writer {
    public:
        x::errors::Error write(const x::telem::Frame &) override {
            return x::errors::VALIDATION;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    std::atomic<size_t> writer_opens = 0;

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        ++this->writer_opens;
        return {std::make_unique<Writer>(), x::errors::NIL};
    }
};

/// @brief it should stop with no spool when the Core refuses a second live frame within
/// the refusal window.
TEST(ForwarderTest, StopsWithNoSpoolOnASecondRefusal) {
    const auto server = std::make_shared<RefusingFactory>();
    Forwarder forwarder(server, {.channels = {1}}, {});
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_AWAITED(forwarder.write(frame(2)).matches(x::errors::VALIDATION));
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::VALIDATION);
    EXPECT_EQ(server->writer_opens.load(), 2);
}

/// @brief a Core that receives frames of up to 10 samples. As with gRPC, a longer frame
/// ends the stream, and the write of it or the next call reports that. It stores the
/// frames of a writer at each commit.
class SmallCore final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::vector<float> values;
    const bool at_write;
    /// @brief each open waits for it.
    const std::shared_future<void> open;

    class Writer final : public ::driver::pipeline::Writer {
        SmallCore &core;
        std::vector<float> values;
        x::errors::Error err;

    public:
        explicit Writer(SmallCore &core): core(core) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            if (this->err) return this->err;
            if (fr.series->at(0).size() > 10) {
                this->err = freighter::RESOURCE_EXHAUSTED;
                return this->core.at_write ? this->err : x::errors::NIL;
            }
            this->values.push_back(fr.series->at(0).at<float>(0));
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error commit() override {
            if (this->err) return this->err;
            std::lock_guard lock(this->core.mu);
            for (const auto value: this->values)
                this->core.values.push_back(value);
            this->values.clear();
            return x::errors::NIL;
        }

        x::errors::Error close() override { return this->err; }
    };

public:
    SmallCore(const bool at_write, std::shared_future<void> open):
        at_write(at_write), open(std::move(open)) {}

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        this->open.wait();
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }

    /// @returns the first value of each frame that the Core took, in order.
    std::vector<float> taken() {
        std::lock_guard lock(this->mu);
        return this->values;
    }
};

/// @brief it should drop each frame that is too large for the Core with no spool, and
/// go on, whether the write of the frame or the next call reports it.
TEST(ForwarderTest, GoesOnWithNoSpoolAfterFramesThatAreTooLarge) {
    for (const bool at_write: {true, false}) {
        SCOPED_TRACE(at_write);
        std::promise<void> open;
        open.set_value();
        const auto core = std::make_shared<SmallCore>(at_write, open.get_future());
        const auto warnings = std::make_shared<Warnings>();
        Forwarder forwarder(
            core,
            {.channels = {1}},
            {.commit_frames = 1, .warn = record(warnings)}
        );
        ASSERT_NIL(forwarder.opened());
        for (int i = 0; i < 6; i++) {
            const size_t samples = i % 2 == 0 ? 1 : 11;
            auto fr = x::telem::Frame(
                1,
                x::telem::Series(std::vector<float>(samples, static_cast<float>(i)))
            );
            ASSERT_NIL(forwarder.write(fr));
        }
        ASSERT_AWAITED_SAME(forwarder.dropped().refused, 3);
        ASSERT_NIL(forwarder.close());
        EXPECT_EQ(forwarder.dropped().total(), 3);
        EXPECT_EQ(core->taken(), (std::vector<float>{0, 2, 4}));
        EXPECT_TRUE(warned(
            *warnings,
            "The Core refused frames",
            "because the Core refused them."
        ));
    }
}

/// @brief adds channels 1 to 4 to fr, each with samples samples. Channels 1 and 2 are
/// time group 0, and channels 3 and 4 are groups 1 and 2. The time of a group is its
/// position plus 1.
void fill_three_groups(x::telem::Frame &fr, const size_t samples) {
    for (const synnax::channel::Key key: {1, 2, 3, 4})
        fr.emplace(
            key,
            x::telem::Series(std::vector<float>(samples, static_cast<float>(key)))
        );
    for (std::uint32_t group = 0; group < 3; group++)
        fr.emplace_time(group, x::telem::Series(x::telem::Timestamp(group + 1)));
}

/// @returns a new frame that fill_three_groups filled.
x::telem::Frame three_groups(const size_t samples) {
    x::telem::Frame fr(4);
    fill_three_groups(fr, samples);
    return fr;
}

/// @brief the config of a writer of three_groups.
const synnax::framer::WriterConfig THREE_GROUPS{
    .channels = {1, 2, 3, 4},
    .time_groups = {{1, 2}, {3}, {4}},
};

/// @brief it should split a frame over the limit between its time groups, with as many
/// whole groups in each frame as fit, and the time of each group in its frame.
TEST(ForwarderTest, SplitsAFrameOverTheLimitBetweenItsTimeGroups) {
    using Channels = std::vector<std::vector<synnax::channel::Key>>;
    struct Case {
        std::string name;
        /// @brief the limit less the bytes of the samples that it has room for.
        size_t samples;
        Channels want;
    };
    // Each channel holds 1,000 samples of 4 bytes.
    const std::vector<Case> cases{
        {"every group fits", 4, {{1, 2, 3, 4}}},
        {"two groups fit", 3, {{1, 2, 3}, {4}}},
        {"one group fits", 2, {{1, 2}, {3, 4}}},
        {"the first group does not fit", 1, {{1, 2}, {3}, {4}}},
    };
    for (const auto &c: cases) {
        SCOPED_TRACE(c.name);
        const auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
        const auto
            server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
                writes
            );
        Forwarder forwarder(
            server,
            THREE_GROUPS,
            {.max_frame_size = c.samples * 4000 + 2000}
        );
        ASSERT_NIL(forwarder.write(three_groups(1000)));
        ASSERT_NIL(forwarder.close());
        EXPECT_EQ(forwarder.dropped().total(), 0);
        Channels got;
        for (const auto &fr: writes->snapshot()) {
            got.push_back(*fr.channels);
            for (const auto &[key, series]: fr) {
                EXPECT_EQ(series.size(), 1000);
                EXPECT_EQ(series.at<float>(0), static_cast<float>(key));
                const std::uint32_t group = key < 3 ? 0 : key - 2;
                const auto *time = fr.time(group);
                ASSERT_NE(time, nullptr);
                EXPECT_EQ(time->at<std::int64_t>(0), group + 1);
            }
            size_t groups = 0;
            for (std::uint32_t group = 0; group < 3; group++)
                if (fr.time(group) != nullptr) groups++;
            EXPECT_EQ(fr.times->size(), groups);
        }
        EXPECT_EQ(got, c.want);
    }
}

/// @brief writes fr to a new forwarder that splits it into single groups.
/// @returns the channels and the time positions of each frame that the Core got.
std::vector<std::pair<std::vector<synnax::channel::Key>, std::vector<std::uint32_t>>>
split_write(x::telem::Frame &fr) {
    const auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        writes
    );
    Forwarder forwarder(server, THREE_GROUPS, {.max_frame_size = 1});
    EXPECT_NIL(forwarder.write(fr));
    EXPECT_NIL(forwarder.close());
    EXPECT_EQ(forwarder.dropped().total(), 0);
    std::vector<
        std::pair<std::vector<synnax::channel::Key>, std::vector<std::uint32_t>>>
        got;
    for (const auto &w: writes->snapshot()) {
        std::vector<std::uint32_t> times;
        if (w.times != nullptr)
            for (const auto &t: *w.times)
                times.push_back(t.group);
        got.emplace_back(*w.channels, times);
    }
    return got;
}

/// @brief it should leave only the groups that it did not take in a frame when a Core
/// error stops it in the middle of a split, so a later writer loses and repeats none.
/// The frame should then keep its group times when the caller fills it again.
TEST(ForwarderTest, LeavesTheGroupsItDidNotTakeWhenItStopsInASplit) {
    const auto server = std::make_shared<GatedFactory>();
    auto fr = three_groups(1);
    {
        // The write reads the clock when the first group in the queue paces the second.
        Forwarder *stopping = nullptr;
        const auto writer = std::this_thread::get_id();
        Forwarder forwarder(
            server,
            THREE_GROUPS,
            {.max_frame_size = 1, .clock = [&stopping, &server, writer] {
                 if (std::this_thread::get_id() == writer && stopping != nullptr) {
                     server->await_started(1);
                     server->lose(x::errors::NOT_SUPPORTED);
                     while (stopping->retry())
                         std::this_thread::yield();
                     stopping = nullptr;
                 }
                 return std::chrono::steady_clock::now();
             }}
        );
        ASSERT_NIL(forwarder.opened());
        stopping = &forwarder;
        ASSERT_OCCURRED_AS(forwarder.write(fr), x::errors::NOT_SUPPORTED);
        ASSERT_EQ(stopping, nullptr);
        ASSERT_OCCURRED_AS(forwarder.close(), x::errors::NOT_SUPPORTED);
        EXPECT_EQ(forwarder.dropped().total(), 1);
    }
    using Got = decltype(split_write(fr));
    auto left = fr.shallow_copy();
    EXPECT_EQ(split_write(left), (Got{{{3}, {1}}, {{4}, {2}}}));
    fr.clear();
    fill_three_groups(fr, 1);
    EXPECT_EQ(split_write(fr), (Got{{{1, 2}, {0}}, {{3}, {1}}, {{4}, {2}}}));
}

/// @brief it should leave no groups in a frame that it split and then dropped, so the
/// frame keeps its group times when the caller fills it again.
TEST(ForwarderTest, KeepsTheTimesOfAFrameFilledAgainAfterItDropsASplit) {
    const auto server = factory(
        std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
    );
    Forwarder forwarder(
        server,
        THREE_GROUPS,
        {.budget = std::make_shared<Budget>(1),
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .max_frame_size = 1}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    auto fr = three_groups(1);
    ASSERT_NIL(forwarder.write(fr));
    EXPECT_EQ(forwarder.dropped().full, 3);
    fr.clear();
    fill_three_groups(fr, 1);
    using Got = decltype(split_write(fr));
    EXPECT_EQ(split_write(fr), (Got{{{1, 2}, {0}}, {{3}, {1}}, {{4}, {2}}}));
    ASSERT_NIL(forwarder.close());
}

/// @brief it should send a frame over the limit whole when its writer has no time
/// groups, as nothing tells which channels share a time.
TEST(ForwarderTest, KeepsAFrameOverTheLimitWithNoTimeGroupsWhole) {
    const auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        writes
    );
    Forwarder forwarder(server, {.channels = {1, 2}}, {.max_frame_size = 1});
    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(1.0f));
    fr.emplace(2, x::telem::Series(2.0f));
    ASSERT_NIL(forwarder.write(fr));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(writes->size(), 1);
    EXPECT_EQ(writes->snapshot()[0].size(), 2);
}

/// @brief it should split the channels that the task held along with the frame, so the
/// spool keeps only those when the Core goes away before it takes the frame.
TEST_F(ForwarderSpoolTest, SpoolsOnlyTheHeldChannelsOfASplitFrame) {
    const auto server = std::make_shared<GatedFactory>();
    const auto fr = three_groups(1);
    const auto held = [](const std::uint32_t key) { return key != 2 && key != 4; };
    {
        Forwarder forwarder(
            server,
            THREE_GROUPS,
            {.spool = this->spool,
             .segment_header =
                 [] {
                     return std::pair<spool::Header, x::errors::Error>{
                         {
                             .cluster = x::uuid::create(),
                             .channels = {1, 2, 3, 4},
                             .data_types = std::vector(4, x::telem::FLOAT32_T),
                             .time_groups = {{1, 2}, {3}, {4}},
                         },
                         x::errors::NIL,
                     };
                 },
             .max_frame_size = 1}
        );
        ASSERT_NIL(forwarder.opened());
        ASSERT_NIL(forwarder.write(fr, {.checked = true, .kept = fr.keep(held)}));
        server->await_started(1);
        server->lose();
        ASSERT_NIL(forwarder.close());
        EXPECT_EQ(forwarder.dropped().total(), 0);
    }
    std::vector<std::vector<synnax::channel::Key>> got;
    for (const auto key: this->spool->segments()) {
        const auto reader = ASSERT_NIL_P(this->spool->open_reader(key));
        while (const auto next = ASSERT_NIL_P(reader->read()))
            got.push_back(*next->channels);
    }
    EXPECT_EQ(got, (std::vector<std::vector<synnax::channel::Key>>{{1}, {3}}));
}

/// @brief it should drop only the frames that are too large for the Core from a run of
/// frames that lack channels, which go to the Core together.
TEST(ForwarderTest, DropsOnlyTheTooLargeFramesOfARunThatLacksChannels) {
    for (const bool at_write: {true, false}) {
        SCOPED_TRACE(at_write);
        std::promise<void> open;
        const auto core = std::make_shared<SmallCore>(at_write, open.get_future());
        Forwarder forwarder(
            core,
            {.channels = {1, 2}},
            {.filter = [](const x::telem::Frame &fr) {
                x::telem::Frame out;
                for (auto [key, series]: fr)
                    if (key != 2) out.emplace(key, series.shallow_copy());
                return out;
            }}
        );
        for (int i = 0; i < 6; i++) {
            const size_t samples = i == 2 || i == 4 ? 11 : 1;
            x::telem::Frame fr(2);
            for (const synnax::channel::Key key: {1, 2})
                fr.emplace(
                    key,
                    x::telem::Series(std::vector<float>(samples, static_cast<float>(i)))
                );
            ASSERT_NIL(forwarder.write(fr));
        }
        open.set_value();
        ASSERT_AWAITED_SAME(core->taken().size(), 4);
        ASSERT_NIL(forwarder.close());
        EXPECT_EQ(core->taken(), (std::vector<float>{0, 1, 3, 5}));
        EXPECT_EQ(forwarder.dropped().refused, 2);
        EXPECT_EQ(forwarder.dropped().total(), 2);
    }
}

/// @brief a Core that takes no frame at or before the last time it holds. As on the
/// Core, such a frame is out of order for the writer that sent the last one, and an
/// overlap for each later writer, and the next call after the write reports it.
class SteppedCore final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    x::telem::Timestamp last{0};
    std::vector<float> values;

    class Writer final : public ::driver::pipeline::Writer {
        SteppedCore &core;
        /// @brief true once the Core took a frame of this writer.
        bool took = false;
        x::errors::Error err;

    public:
        explicit Writer(SteppedCore &core): core(core) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            if (this->err) return this->err;
            std::lock_guard lock(this->core.mu);
            const auto &series = fr.series->at(0);
            if (series.time_range.start <= this->core.last) {
                this->err = this->took ? x::errors::Error(
                                             x::errors::VALIDATION,
                                             "time out of order"
                                         )
                                       : x::errors::Error(x::errors::OVERLAP, "");
                return x::errors::NIL;
            }
            this->took = true;
            this->core.last = series.time_range.start;
            this->core.values.push_back(series.at<float>(0));
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error commit() override { return this->err; }

        x::errors::Error close() override { return this->err; }
    };

public:
    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }

    /// @returns the values that the Core took, in order.
    std::vector<float> taken() {
        std::lock_guard lock(this->mu);
        return this->values;
    }
};

/// @brief it should go on with no spool after the clock of the host steps back, drop
/// and count each frame at a time that the Core holds, and store the frames after them.
TEST(ForwarderTest, GoesOnWithNoSpoolWhenTheClockOfTheHostStepsBack) {
    const auto core = std::make_shared<SteppedCore>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        core,
        {.channels = {1}},
        {.commit_frames = 1,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    ASSERT_NIL(forwarder.opened());
    const auto second = [](const int n) {
        return x::telem::Timestamp(n * x::telem::SECOND);
    };
    // The clock steps back by 5 s after the sixth frame.
    for (int i = 0; i < 6; i++)
        ASSERT_NIL(forwarder.write(at(static_cast<float>(i), second(i + 1))));
    for (int i = 6; i < 13; i++)
        ASSERT_NIL(forwarder.write(at(static_cast<float>(i), second(i - 4))));
    ASSERT_AWAITED_SAME(core->taken().size(), 8);
    EXPECT_EQ(core->taken(), (std::vector<float>{0, 1, 2, 3, 4, 5, 11, 12}));
    EXPECT_EQ(forwarder.dropped().unconfirmed, 5);
    EXPECT_EQ(forwarder.dropped().total(), 5);
    EXPECT_TRUE(std::ranges::any_of(warnings->snapshot(), [](const auto &w) {
        return w.first == "The Core refused frames" &&
               w.second.contains("time out of order") &&
               w.second.contains("Dropped 1 frame");
    }));
    ASSERT_NIL(forwarder.close());
}

/// @brief it should stop when the Core refuses a live frame again with no frame sent
/// since the last refusal, as for an error that each frame repeats.
TEST_F(ForwarderSpoolTest, StopsWhenTheCoreRefusesEachFrame) {
    const auto server = std::make_shared<RefusingFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(1)));
    size_t writes = 1;
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                writes++;
                return forwarder.write(frame(2)).matches(x::errors::VALIDATION);
            }();
        },
        "[&] { writes++; return forwarder.write(frame(2)).matches(x::errors::VALIDATION); }()"
    ));
    static_cast<void>(forwarder.close());
    // The replay sends each refused frame in its batch, then alone.
    EXPECT_LE(server->writer_opens.load(), 2 * writes + 2);
}

/// @brief it should stop when the Core refuses a frame of each writer, though the
/// client reports each refusal at the write after the refused frame.
TEST_F(ForwarderSpoolTest, StopsWhenTheCoreRefusesAFrameOfEachWriter) {
    // Each writer takes ten frames and then refuses the next, since the writers share
    // the list of written frames.
    std::vector<int> refuse_at(16);
    for (int i = 0; i < 16; i++)
        refuse_at[i] = 10 * (i + 1);
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        refuse_at
    );
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    float value = 0;
    ASSERT_AWAITED(forwarder.write(frame(value++)).matches(x::errors::VALIDATION));
    static_cast<void>(forwarder.close());
    EXPECT_LE(server->writer_opens.load(), 3);
}

/// @brief it should go on after the Core refuses a frame of a writer that takes a
/// shared channel, when another writer sent a later frame first.
TEST_F(ForwarderSpoolTest, GoesOnAfterTheCoreRefusesALateFrameOfATaker) {
    const auto core = std::make_shared<ControlCore>();
    const auto high_warnings = std::make_shared<Warnings>();
    Forwarder low(core, taker("low", 100), hour_backoff(this->spool));
    Forwarder high(
        core,
        taker("high", 0),
        hour_backoff(this->spool, record(high_warnings))
    );
    ASSERT_NIL(low.opened());
    ASSERT_NIL(high.opened());
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    ASSERT_NIL(low.write(at(0, base + x::telem::MILLISECOND * 10)));
    ASSERT_AWAITED_SAME(core->taken().size(), 1);
    ASSERT_NIL(high.set_authority({.keys = {}, .authorities = {200}}));
    ASSERT_NIL(high.write(at(1, base + x::telem::MILLISECOND * 5)));
    ASSERT_AWAITED(warned(*high_warnings, "The Core refused frames"));
    ASSERT_NIL(high.write(at(1, base + x::telem::MILLISECOND * 20)));
    ASSERT_AWAITED_SAME(core->taken().size(), 2);
    ASSERT_NIL(high.close());
    ASSERT_NIL(low.close());
    ASSERT_EQ(core->taken(), (std::vector<float>{0, 1}));
}

/// @brief it should show a live frame that the Core refused on the task status, and
/// say that the Driver sends the frames again.
TEST_F(ForwarderSpoolTest, ShowsALiveFrameThatTheCoreRefused) {
    const auto core = std::make_shared<ControlCore>();
    const auto high_warnings = std::make_shared<Warnings>();
    Forwarder low(core, taker("low", 100), hour_backoff(this->spool));
    Forwarder high(
        core,
        taker("high", 0),
        hour_backoff(this->spool, record(high_warnings))
    );
    ASSERT_NIL(low.opened());
    ASSERT_NIL(high.opened());
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    ASSERT_NIL(low.write(at(0, base + x::telem::MILLISECOND * 10)));
    ASSERT_AWAITED_SAME(core->taken().size(), 1);
    ASSERT_NIL(high.set_authority({.keys = {}, .authorities = {200}}));
    ASSERT_NIL(high.write(at(1, base + x::telem::MILLISECOND * 5)));
    ASSERT_AWAITED(
        warned(*high_warnings, "The Core refused frames", "sends each frame again")
    );
    ASSERT_NIL(high.close());
    ASSERT_NIL(low.close());
}

/// @brief it should spool a frame that a task wrote during an outage, when another
/// task takes the channel before the forwarder stores the frame.
TEST_F(ForwarderSpoolTest, KeepsAFrameWrittenBeforeAHandOffDuringAnOutage) {
    const auto core = std::make_shared<ControlCore>();
    const auto handing_off = std::make_shared<std::atomic<bool>>(false);
    const auto taken = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        core,
        {.channels = {1},
         .subject = control::testutil::writer_subject({.key = "low", .name = "low"})},
        {.budget = this->budget,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1}),
         // The other task takes the channel right after the write keeps the frame.
         .filter = [handing_off, taken](const x::telem::Frame &fr) {
             if (taken->load()) return x::telem::Frame();
             if (handing_off->load()) *taken = true;
             return fr.shallow_copy();
         }}
    );
    ASSERT_NIL(forwarder.opened());
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    ASSERT_NIL(forwarder.write(at(0, base)));
    ASSERT_AWAITED_SAME(core->taken().size(), 1);
    core->lose();
    ASSERT_NIL(forwarder.write(at(1, base + x::telem::MILLISECOND)));
    ASSERT_TRUE(this->awaited(
        [&] { return marked(*this->spool, 1); },
        "the spool to mark channel 1"
    ));
    // The spool takes frame 0 at the live error, before frame 1 leaves the queue. The
    // test hands off only once the spool holds frame 1, as a real hand-off queues
    // behind it.
    ASSERT_TRUE(
        this->awaited([&] { return this->budget->used() == 0; }, "the queue to empty")
    );
    *handing_off = true;
    ASSERT_NIL(forwarder.write(at(2, base + x::telem::MILLISECOND * 2)));
    ASSERT_TRUE(taken->load());
    core->up();
    forwarder.retry();
    ASSERT_TRUE(this->awaited(
        [&] { return core->taken().size() >= 3; },
        "the Core to take 3 frames"
    ));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(core->taken(), (std::vector<float>{0, 1, 2}));
}

/// @brief it should send a replay whose commit the Core refuses again frame by frame,
/// and drop and count only the frame whose own commit the Core refuses.
TEST_F(ForwarderSpoolTest, SkipsTheFrameOfAReplayWhoseCommitTheCoreRefuses) {
    const auto core = std::make_shared<OrderedCore>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        core,
        {.channels = {1}, .subject = TASK},
        {.budget = this->budget,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = header_of({1})}
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    for (int i = 1; i <= 3; i++)
        ASSERT_NIL(
            forwarder.write(at(static_cast<float>(i), base + x::telem::MILLISECOND * i))
        );
    ASSERT_TRUE(awaited(
        [&] { return same(this->budget->used(), 0); },
        "this->budget->used() == 0"
    ));
    // The commit of the replay, then the commit of its first frame alone.
    core->refuse_commits = 2;
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    // The first replay also takes frames before the Core refuses its commit.
    ASSERT_TRUE(awaited(
        [&] { return (core->taken() == std::vector<float>{2, 3}); },
        "(core->taken() == std::vector<float>{2, 3})"
    ));
    ASSERT_NIL(forwarder.write(at(4, x::telem::Timestamp::now())));
    ASSERT_TRUE(awaited(
        [&] { return same(core->taken().size(), 3); },
        "core->taken().size() == 3"
    ));
    ASSERT_EQ(core->taken(), (std::vector<float>{2, 3, 4}));
    ASSERT_EQ(forwarder.dropped().refused, 1);
    ASSERT_TRUE(awaited(
        [&] { return warned(*warnings, "The Core refused frames"); },
        "warned(*warnings, \"The Core refused frames\")"
    ));
    ASSERT_NIL(forwarder.close());
}

/// @brief it should replay the frames of a spill with the filter from before an
/// authority change that comes while the replay waits for the spill to store them.
TEST_F(ForwarderSpoolTest, ReplaysASpillWithTheFilterBeforeAChangeDuringItsEnd) {
    const auto server = std::make_shared<GatedFactory>();
    x::defer::defer release_server([&server] { server->allow(1000); });
    // A frame before the open is backlog, which the budget does not count.
    auto opened = std::make_shared<std::atomic<bool>>(false);
    auto handed_off = std::make_shared<std::atomic<bool>>(false);
    // Once held, a segment open waits for the disk.
    auto held = std::make_shared<std::atomic<bool>>(false);
    std::promise<void> disk;
    const auto disk_ready = disk.get_future().share();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .on_open = [opened] { *opened = true; },
         .spool = this->spool,
         .segment_header =
             [held, disk_ready] {
                 if (held->load()) disk_ready.wait();
                 return segment_header()();
             },
         .spill_size = 2 * FRAME_SIZE,
         // The task gives up its channels at the change.
         .filter =
             [handed_off](const x::telem::Frame &fr) {
                 if (handed_off->load()) return x::telem::Frame();
                 return fr.shallow_copy();
             }}
    );
    ASSERT_TRUE(awaited([&] { return opened->load(); }, "opened->load()"));
    *held = true;
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_TRUE(awaited(
        [&] { return same(server->started.load(), 1); },
        "server->started.load() == 1"
    ));
    constexpr int frames = 9;
    std::atomic<int> returned = 1;
    std::thread writer([&] {
        for (int i = 1; i < frames; i++) {
            ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
            returned++;
        }
    });
    // Frames 1 to 3 wait in the queue, frames 4 and 5 in the spill, which waits for
    // the disk, and the write of frame 6 waits for the spill.
    ASSERT_TRUE(
        awaited([&] { return same(returned.load(), 6); }, "returned.load() == 6")
    );
    // The replay ends the spill and waits for its thread, so the write of frame 6
    // returns.
    server->allow(1000);
    writer.join();
    ASSERT_NIL(forwarder.set_authority(
        {.keys = {1}, .authorities = {0}},
        [](const x::telem::Frame &fr) { return fr.shallow_copy(); }
    ));
    *handed_off = true;
    disk.set_value();
    ASSERT_NIL(forwarder.close());
    auto written = server->written_values();
    std::erase(written, GatedFactory::AUTHORITY_MARK);
    std::vector<float> expected(frames);
    for (int i = 0; i < frames; i++)
        expected[i] = static_cast<float>(i);
    ASSERT_EQ(written, expected);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should spool its queue and stop with the error when the Core refuses a
/// live frame again within the refusal window.
TEST_F(ForwarderSpoolTest, SpoolsItsQueueWhenItStopsAtARepeatedRefusal) {
    using ::driver::pipeline::testutil::OpType;
    // The first writer refuses frame 1. The backlog writer sends it, and frame 0
    // again, as the writer sent frame 0 with no commit after it. The second writer
    // takes frame 2, then refuses frame 3.
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<int>{1, 2}
    );
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    const auto writes = [&server] {
        return std::ranges::count(server->ops->snapshot(), OpType::Write);
    };
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_TRUE(awaited(
        [&] { return same(server->persisted->size(), 2); },
        "server->persisted->size() == 2"
    ));
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_TRUE(awaited(
        [&] { return same(server->writes->size(), 2); },
        "server->writes->size() == 2"
    ));
    ASSERT_NIL(forwarder.write(frame(3)));
    ASSERT_TRUE(awaited([&] { return same(writes(), 4); }, "writes() == 4"));
    ASSERT_TRUE(awaited(
        [&] { return forwarder.write(frame(4)).matches(x::errors::VALIDATION); },
        "forwarder.write(frame(4)).matches(x::errors::VALIDATION)"
    ));
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::VALIDATION);
    // The frames written before the stop go to the spool after frame 2, which the
    // writer sent with no commit after it, and frame 3.
    const auto spooled = this->spooled();
    ASSERT_GE(spooled.size(), 2);
    ASSERT_EQ(spooled[0], 2);
    ASSERT_EQ(spooled[1], 3);
    for (std::size_t i = 2; i < spooled.size(); i++)
        ASSERT_EQ(spooled[i], 4);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should not spill a frame of which the task held no channel.
TEST_F(ForwarderSpoolTest, SpillsNoFrameOfWhichTheTaskHeldNoChannel) {
    const auto server = std::make_shared<StuckFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .spool = this->spool,
         .segment_header = segment_header(),
         .filter = [](const x::telem::Frame &fr) { return fr.shallow_copy(); }}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 10; i++) {
        auto fr = frame(static_cast<float>(i));
        ASSERT_NIL(forwarder.write(fr, {.checked = true, .kept = x::telem::Frame()}));
    }
    ASSERT_NIL(forwarder.close());
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should open after an outage at the newest authority of the outage, and
/// send none of its changes, so the reconnect does not take back a channel that the
/// task gave up.
TEST_F(ForwarderSpoolTest, OpensAtTheAuthorityItLoweredToDuringAnOutage) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{freighter::UNREACHABLE}
    );
    Forwarder forwarder(
        server,
        {.channels = {1}, .authorities = {200}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.set_authority({.authorities = {50}}));
    ASSERT_NIL(forwarder.set_authority({.authorities = {150}}));
    ASSERT_NIL(forwarder.write(frame(2)));
    forwarder.retry();
    ASSERT_TRUE(awaited(
        [&] { return same(server->writer_opens.load(), 2); },
        "server->writer_opens.load() == 2"
    ));
    ASSERT_EQ(
        server->last_config().authorities,
        (std::vector<x::control::Authority>{150})
    );
    ASSERT_NIL(forwarder.close());
    std::vector<x::control::Authority> sent;
    for (const auto &auth: server->authority_changes->snapshot())
        sent.insert(sent.end(), auth.authorities.begin(), auth.authorities.end());
    ASSERT_TRUE(sent.empty());
    ASSERT_EQ(server->persisted->size(), 2);
}

/// @brief it should open at the authority that its queued frames were written with,
/// and not at a lower authority that is still in the queue, so the Core takes those
/// frames before the change.
TEST(ForwarderTest, OpensAtTheAuthorityOfItsQueuedFrames) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{freighter::UNREACHABLE}
    );
    Forwarder forwarder(
        server,
        {.channels = {1}, .authorities = {200}},
        {.breaker = {.base_interval = x::telem::HOUR}}
    );
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.set_authority({.authorities = {50}}));
    forwarder.retry();
    ASSERT_TRUE(awaited(
        [&] { return same(server->writer_opens.load(), 2); },
        "server->writer_opens.load() == 2"
    ));
    ASSERT_EQ(
        server->last_config().authorities,
        (std::vector<x::control::Authority>{200})
    );
    ASSERT_TRUE(awaited(
        [&] { return same(server->authority_changes->size(), 1); },
        "server->authority_changes->size() == 1"
    ));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writes->size(), 1);
    ASSERT_EQ(
        server->authority_changes->at(0).authorities,
        (std::vector<x::control::Authority>{50})
    );
}

/// @brief it should open at the authority of an outage decrease while the backlog
/// skips the frames that the Core holds.
TEST_F(ForwarderSpoolTest, KeepsTheOutageCapWhileItSkipsHeldFrames) {
    const auto server = std::make_shared<GatedFactory>();
    server->lose();
    const auto budget = std::make_shared<Budget>(OutageConfig{}.queue_size);
    Forwarder forwarder(
        server,
        {.channels = {1}, .authorities = {200}},
        {.budget = budget,
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = segment_header()}
    );
    for (int i = 0; i < 4; i++)
        ASSERT_NIL(forwarder.write(stamped(static_cast<float>(i))));
    ASSERT_NIL(forwarder.set_authority({.authorities = {50}}));
    // The backoff moves the frames and the decrease into the outage.
    ASSERT_TRUE(
        awaited([&] { return same(budget->used(), 0); }, "budget->used() == 0")
    );
    // The Core holds the first frames, so the replay reopens past them.
    server->hold({0, 1}, stamp(1));
    server->allow(1000);
    server->restore();
    ASSERT_TRUE(forwarder.retry());
    ASSERT_TRUE(awaited(
        [&] { return same(server->persisted_values().size(), 2); },
        "server->persisted_values().size() == 2"
    ));
    ASSERT_EQ(server->persisted_values(), (std::vector<float>{2, 3}));
    ASSERT_EQ(
        std::ranges::count(server->written_values(), GatedFactory::AUTHORITY_MARK),
        0
    );
    ASSERT_NIL(forwarder.close());
    size_t opens = 0;
    for (const auto &authorities: server->authorities()) {
        // The checks for held frames open at authority 0.
        if (authorities == std::vector<x::control::Authority>{0}) continue;
        opens++;
        ASSERT_EQ(authorities, (std::vector<x::control::Authority>{50}));
    }
    ASSERT_GE(opens, 1);
}

/// @brief a Core that refuses a synnax::framer::PersistOnly writer in the claim of the
/// live writers as held. As in the Core, live writers share one claim. An open moves
/// its start back, and the first frame that any of them writes moves it to that frame.
/// A writer with no start claims from the time of the open, on the clock of the Core.
class ClaimingCore final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::map<std::int64_t, float> stored;
    std::set<std::string> away;
    /// @brief the open live writers, which share the claim.
    std::set<const void *> holders;
    /// @brief the start of the claim. A live writer with no start claims no time until
    /// its first frame.
    std::optional<x::telem::Timestamp> claim_start;
    std::map<std::string, std::vector<x::telem::Timestamp>> live_starts;

    /// @returns true when the claim reaches time. Requires mu.
    [[nodiscard]] bool claimed(const x::telem::Timestamp time) const {
        return !this->holders.empty() && this->claim_start &&
             *this->claim_start <= time;
    }

    class Writer final : public ::driver::pipeline::Writer {
        ClaimingCore &core;
        const std::string name;
        const bool bounded;
        std::map<std::int64_t, float> pending;

    public:
        Writer(ClaimingCore &core, std::string name, const bool bounded):
            core(core), name(std::move(name)), bounded(bounded) {}

        ~Writer() override {
            std::lock_guard lock(this->core.mu);
            this->core.holders.erase(this);
            if (this->core.holders.empty()) this->core.claim_start.reset();
        }

        x::errors::Error write(const x::telem::Frame &fr) override {
            std::lock_guard lock(this->core.mu);
            if (this->core.away.contains(this->name)) return freighter::UNREACHABLE;
            const auto time = fr.series->at(0).time_range.start;
            const auto value = fr.at<float>(1, 0);
            if (this->bounded) {
                this->pending[time.nanoseconds()] = value;
                return x::errors::NIL;
            }
            if (!this->core.claim_start) this->core.claim_start = time;
            this->core.stored[time.nanoseconds()] = value;
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error
        set_authority(const ::driver::pipeline::Authorities &) override {
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error commit() override {
            std::lock_guard lock(this->core.mu);
            if (this->core.away.contains(this->name)) return freighter::UNREACHABLE;
            if (this->pending.empty()) return x::errors::NIL;
            const x::telem::Timestamp last(this->pending.rbegin()->first);
            if (this->core.claimed(last)) {
                ++this->core.refusals;
                this->pending.clear();
                return x::errors::Error(x::errors::HELD_WRITE, "held");
            }
            this->core.stored.merge(this->pending);
            this->pending.clear();
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    /// @brief the opens that failed as unreachable.
    std::atomic<int> failed_opens = 0;
    /// @brief the opens and commits refused as held.
    std::atomic<int> refusals = 0;
    /// @brief runs in each open of a live writer, with the name of its subject.
    std::function<void(const std::string &)> on_live_open;

    /// @brief fails the writers of name as unreachable while lost.
    void set_lost(const std::string &name, const bool lost) {
        std::lock_guard lock(this->mu);
        if (lost)
            this->away.insert(name);
        else
            this->away.erase(name);
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        const auto &name = config.subject.name;
        const bool bounded = config.mode == synnax::framer::PersistOnly;
        std::unique_lock lock(this->mu);
        if (this->away.contains(name)) {
            ++this->failed_opens;
            return {nullptr, freighter::UNREACHABLE};
        }
        if (bounded && this->claimed(config.start)) {
            ++this->refusals;
            return {nullptr, x::errors::Error(x::errors::HELD, "held")};
        }
        auto writer = std::make_unique<Writer>(*this, name, bounded);
        if (bounded) return {std::move(writer), x::errors::NIL};
        // Every live writer opens with no start, so it claims no time at the open.
        this->live_starts[name].push_back(config.start);
        this->holders.insert(writer.get());
        lock.unlock();
        if (this->on_live_open) this->on_live_open(name);
        return {std::move(writer), x::errors::NIL};
    }

    /// @returns the stored values in time order.
    std::vector<float> values() {
        std::lock_guard lock(this->mu);
        std::vector<float> values;
        values.reserve(this->stored.size());
        for (const auto &[_, value]: this->stored)
            values.push_back(value);
        return values;
    }

    /// @returns the start of each open of a live writer of name that reached the Core,
    /// in order.
    std::vector<x::telem::Timestamp> starts(const std::string &name) {
        std::lock_guard lock(this->mu);
        return this->live_starts[name];
    }
};

/// @brief two forwarders that hand channel 1 from high to low during an outage.
class ForwarderHandOffTest : public ForwarderSpoolTest {
protected:
    void TearDown() override {
        this->high = nullptr;
        this->low = nullptr;
        ForwarderSpoolTest::TearDown();
    }

    std::shared_ptr<ClaimingCore> core = std::make_shared<ClaimingCore>();
    x::telem::Timestamp base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    std::unique_ptr<Forwarder> high;
    std::unique_ptr<Forwarder> low;

    std::unique_ptr<Forwarder>
    open(const std::string &name, const x::telem::TimeSpan retry) {
        return std::make_unique<Forwarder>(
            this->core,
            synnax::framer::WriterConfig{
                .channels = {1},
                .subject = control::testutil::writer_subject(
                    {.key = name, .name = name}
                )
            },
            ForwarderConfig{
                .breaker = {.base_interval = retry},
                .spool = this->spool,
                .segment_header = header_of({1})
            }
        );
    }

    /// @brief opens both forwarders with no Core, and spools the values 4 to 6 of low
    /// with a mark. With no other retry before an hour, a refusal of the Core stays.
    void spool_low() {
        this->core->set_lost("high", true);
        this->core->set_lost("low", true);
        this->high = this->open("high", x::telem::HOUR);
        this->low = this->open("low", x::telem::HOUR);
        ASSERT_TRUE(awaited(
            [&] { return same(this->core->failed_opens.load(), 2); },
            "this->core->failed_opens.load() == 2"
        ));
        for (int i = 4; i <= 6; i++)
            ASSERT_NIL(this->low->write(this->sample(i)));
        ASSERT_TRUE(awaited(
            [&] { return this->first_mark() == this->time(4); },
            "this->first_mark() == this->time(4)"
        ));
    }

    /// @brief spools the values 1 to 3 of high and 4 to 6 of low, each with a mark. A
    /// retry spools what is left of them before it opens a writer.
    void hand_off() {
        ASSERT_NO_FATAL_FAILURE(this->spool_low());
        for (int i = 1; i <= 3; i++)
            ASSERT_NIL(this->high->write(this->sample(i)));
        ASSERT_TRUE(awaited(
            [&] { return this->first_mark() == this->time(1); },
            "this->first_mark() == this->time(1)"
        ));
    }

    [[nodiscard]] std::optional<x::telem::Timestamp> first_mark() const {
        return this->spool->order().first_forwarder({1});
    }

    void reach_core() {
        this->core->set_lost("high", false);
        this->core->set_lost("low", false);
    }

    void expect_no_drops() {
        ASSERT_NIL(this->high->close());
        ASSERT_NIL(this->low->close());
        ASSERT_EQ(this->high->dropped().total(), 0);
        ASSERT_EQ(this->low->dropped().total(), 0);
        ASSERT_TRUE(this->spool->order().empty());
    }

    [[nodiscard]] x::telem::Timestamp time(const int i) const {
        return this->base + x::telem::MILLISECOND * i;
    }

    [[nodiscard]] x::telem::Frame sample(const int i) const {
        return at(static_cast<float>(i), this->time(i));
    }
};

/// @brief it should store the outages of both forwarders while neither writes a live
/// frame, when the one with the earlier outage reopens first.
TEST_F(ForwarderHandOffTest, StoresBothOutagesWithNoLiveFrame) {
    this->hand_off();
    this->reach_core();
    ASSERT_TRUE(this->high->retry());
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->values().size(), 3); },
        "this->core->values().size() == 3"
    ));
    ASSERT_TRUE(this->low->retry());
    ASSERT_TRUE(awaited(
        [&] { return this->core->refusals > 0 || this->core->values().size() == 6; },
        "this->core->refusals > 0 || this->core->values().size() == 6"
    ));
    ASSERT_EQ(this->core->refusals, 0);
    ASSERT_EQ(this->core->values(), (std::vector<float>{1, 2, 3, 4, 5, 6}));
    this->expect_no_drops();
}

/// @brief it should store both outages when the forwarder with the later outage reopens
/// first and writes a live frame before the other one reopens.
TEST_F(ForwarderHandOffTest, StoresBothOutagesWhenTheLaterReopensFirst) {
    this->hand_off();
    this->reach_core();
    ASSERT_TRUE(this->low->retry());
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->starts("low").size(), 1); },
        "this->core->starts(\"low\").size() == 1"
    ));
    ASSERT_NIL(this->low->write(this->sample(7)));
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->values().size(), 1); },
        "this->core->values().size() == 1"
    ));
    ASSERT_TRUE(this->high->retry());
    ASSERT_TRUE(awaited(
        [&] { return this->core->refusals > 0 || this->core->values().size() == 7; },
        "this->core->refusals > 0 || this->core->values().size() == 7"
    ));
    ASSERT_EQ(this->core->refusals, 0);
    ASSERT_EQ(this->core->values(), (std::vector<float>{1, 2, 3, 4, 5, 6, 7}));
    this->expect_no_drops();
}

/// @brief it should store the live frames that the task read before the live writer
/// opened, which the forwarder gets during the open and after it.
TEST_F(ForwarderHandOffTest, StoresLiveFramesFromBeforeTheOpen) {
    this->hand_off();
    this->core->on_live_open = [this](const std::string &name) {
        if (name == "high") ASSERT_NIL(this->high->write(this->sample(7)));
    };
    this->reach_core();
    ASSERT_TRUE(this->high->retry());
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->values().size(), 4); },
        "this->core->values().size() == 4"
    ));
    ASSERT_EQ(this->core->starts("high"), std::vector{x::telem::Timestamp(0)});
    ASSERT_NIL(this->high->write(this->sample(8)));
    ASSERT_TRUE(this->low->retry());
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->values().size(), 8); },
        "this->core->values().size() == 8"
    ));
    ASSERT_EQ(this->core->values(), (std::vector<float>{1, 2, 3, 4, 5, 6, 7, 8}));
    ASSERT_EQ(this->core->refusals, 0);
    this->expect_no_drops();
}

/// @brief it should store a frame that another forwarder spools after the live writer
/// opened, before the live writer writes a frame.
TEST_F(ForwarderHandOffTest, StoresAFrameSpooledAfterTheOpenOfAnother) {
    this->core->set_lost("high", true);
    this->core->set_lost("low", true);
    this->high = this->open("high", x::telem::HOUR);
    this->low = this->open("low", x::telem::MILLISECOND);
    ASSERT_TRUE(awaited(
        [&] { return at_least(this->core->failed_opens.load(), 2); },
        "this->core->failed_opens.load() >= 2"
    ));
    ASSERT_NIL(this->high->write(this->sample(1)));
    ASSERT_TRUE(awaited(
        [&] { return this->first_mark() == this->time(1); },
        "this->first_mark() == this->time(1)"
    ));
    this->core->set_lost("high", false);
    ASSERT_TRUE(this->high->retry());
    ASSERT_TRUE(awaited(
        [&] { return this->spool->order().empty(); },
        "this->spool->order().empty()"
    ));
    ASSERT_NIL(this->low->write(this->sample(2)));
    ASSERT_TRUE(awaited(
        [&] { return this->first_mark() == this->time(2); },
        "this->first_mark() == this->time(2)"
    ));
    this->core->set_lost("low", false);
    ASSERT_TRUE(awaited(
        [&] { return this->core->refusals > 0 || this->core->values().size() == 2; },
        "this->core->refusals > 0 || this->core->values().size() == 2"
    ));
    ASSERT_EQ(this->core->refusals, 0);
    ASSERT_EQ(this->core->values(), (std::vector<float>{1, 2}));
    ASSERT_NIL(this->high->write(this->sample(3)));
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->values().size(), 3); },
        "this->core->values().size() == 3"
    ));
    ASSERT_EQ(this->core->values(), (std::vector<float>{1, 2, 3}));
    this->expect_no_drops();
}

/// @brief it should open its live writer with no start, so the drainer can still write
/// the frames that it has on the channels of the writer.
TEST_F(ForwarderHandOffTest, LeavesTheFramesOfTheDrainerFree) {
    this->core->set_lost("high", true);
    this->high = this->open("high", x::telem::HOUR);
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->failed_opens.load(), 1); },
        "this->core->failed_opens.load() == 1"
    ));
    ASSERT_NIL(this->high->write(this->sample(1)));
    ASSERT_TRUE(awaited(
        [&] { return this->first_mark() == this->time(1); },
        "this->first_mark() == this->time(1)"
    ));
    this->core->set_lost("high", false);
    ASSERT_TRUE(this->high->retry());
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->values().size(), 1); },
        "this->core->values().size() == 1"
    ));
    ASSERT_EQ(this->core->starts("high"), std::vector{x::telem::Timestamp(0)});
    const auto drainer = ASSERT_NIL_P(this->core->open_writer(
        {.channels = {1},
         .start = this->time(4),
         .subject = control::testutil::writer_subject(
             {.key = "drainer", .name = "drainer"}
         ),
         .mode = synnax::framer::PersistOnly},
        nullptr
    ));
    ASSERT_NIL(drainer->write(this->sample(4)));
    ASSERT_NIL(drainer->commit());
    ASSERT_NIL(this->high->write(this->sample(5)));
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->values().size(), 3); },
        "this->core->values().size() == 3"
    ));
    ASSERT_EQ(this->core->values(), (std::vector<float>{1, 4, 5}));
    ASSERT_EQ(this->core->refusals, 0);
    ASSERT_NIL(this->high->close());
}

/// @brief it should store the outage of another forwarder while it has no outage and no
/// live frame.
TEST_F(ForwarderHandOffTest, StoresTheOutageOfAnotherWhileItHasNone) {
    this->spool_low();
    this->reach_core();
    ASSERT_TRUE(this->high->retry());
    ASSERT_TRUE(awaited(
        [&] { return same(this->core->starts("high").size(), 1); },
        "this->core->starts(\"high\").size() == 1"
    ));
    ASSERT_TRUE(this->low->retry());
    ASSERT_TRUE(awaited(
        [&] { return this->core->refusals > 0 || this->core->values().size() == 3; },
        "this->core->refusals > 0 || this->core->values().size() == 3"
    ));
    ASSERT_EQ(this->core->refusals, 0);
    ASSERT_EQ(this->core->values(), (std::vector<float>{4, 5, 6}));
    this->expect_no_drops();
}

/// @brief a Core that stores the frames of each writer as one domain, from the start of
/// the writer, or its first frame without a start, to its last committed frame. It
/// refuses a commit whose domain overlaps the domain of another writer, as Cesium does.
class DomainCore final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::map<std::int64_t, float> stored;
    /// @brief the domain of each writer that committed, by writer.
    std::map<const void *, x::telem::TimeRange> domains;

    class Writer final : public ::driver::pipeline::Writer {
        DomainCore &core;
        x::telem::Timestamp start;
        std::map<std::int64_t, float> pending;

    public:
        Writer(DomainCore &core, const x::telem::Timestamp start):
            core(core), start(start) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            if (this->core.down) return freighter::UNREACHABLE;
            std::lock_guard lock(this->core.mu);
            const auto time = fr.series->at(0).time_range.start;
            if (this->start == x::telem::Timestamp(0)) this->start = time;
            this->pending[time.nanoseconds()] = fr.at<float>(1, 0);
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error
        set_authority(const ::driver::pipeline::Authorities &) override {
            if (this->core.down) return freighter::UNREACHABLE;
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error commit() override {
            if (this->core.down) return freighter::UNREACHABLE;
            std::lock_guard lock(this->core.mu);
            if (this->pending.empty()) return x::errors::NIL;
            const x::telem::TimeRange domain{
                this->start,
                x::telem::Timestamp(this->pending.rbegin()->first + 1)
            };
            for (const auto &[writer, other]: this->core.domains)
                if (writer != this && domain.start < other.end &&
                    other.start < domain.end) {
                    ++this->core.refusals;
                    this->pending.clear();
                    return x::errors::Error(x::errors::OVERLAP, "overlap");
                }
            this->core.domains[this] = domain;
            this->core.stored.merge(this->pending);
            this->pending.clear();
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    /// @brief true while each open and write fails as unreachable.
    std::atomic<bool> down = true;
    /// @brief the commits refused as an overlap.
    std::atomic<int> refusals = 0;

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        if (this->down) return {nullptr, freighter::UNREACHABLE};
        return {std::make_unique<Writer>(*this, config.start), x::errors::NIL};
    }

    /// @returns the stored values in time order.
    std::vector<float> values() {
        std::lock_guard lock(this->mu);
        std::vector<float> values;
        values.reserve(this->stored.size());
        for (const auto &[_, value]: this->stored)
            values.push_back(value);
        return values;
    }
};

/// @brief it should leave the gap in its outage free for the outage of a task that took
/// its channel and stopped before the Core returned, while it still runs.
TEST_F(ForwarderSpoolTest, LeavesTheGapOfAStoppedHandOffToTheDrainer) {
    const auto core = std::make_shared<DomainCore>();
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    const auto time = [&](const int i) { return base + x::telem::MILLISECOND * i; };
    const auto sample = [&](const int i) { return at(static_cast<float>(i), time(i)); };
    Forwarder giver(
        core,
        {.channels = {1},
         .subject = control::testutil::writer_subject(
             {.key = "giver", .name = "giver"}
         )},
        hour_backoff(this->spool)
    );
    for (int i = 1; i <= 3; i++)
        ASSERT_NIL(giver.write(sample(i)));
    {
        Forwarder taker(
            core,
            {.channels = {1},
             .subject = control::testutil::writer_subject(
                 {.key = "taker", .name = "taker"}
             )},
            {.breaker = {.base_interval = x::telem::HOUR},
             .spool = this->spool,
             .segment_header = header_of({1})}
        );
        for (int i = 4; i <= 6; i++)
            ASSERT_NIL(taker.write(sample(i)));
        ASSERT_NIL(taker.close());
    }
    for (int i = 7; i <= 9; i++)
        ASSERT_NIL(giver.write(sample(i)));
    ASSERT_TRUE(awaited(
        [&] { return this->spool->order().first_forwarder({1}) == time(1); },
        "this->spool->order().first_forwarder({1}) == time(1)"
    ));
    const auto keys = this->spool->segments();
    ASSERT_EQ(keys.size(), 1);
    core->down = false;
    ASSERT_TRUE(giver.retry());
    // The drainer sends the segment of the taker once no forwarder has an earlier
    // mark on its channel.
    ASSERT_TRUE(awaited(
        [&] {
            return [&] {
                const auto first = this->spool->order().first_forwarder({1});
                return !first || time(4) < *first;
            }();
        },
        "[&] { const auto first = this->spool->order().first_forwarder({1}); return !first || time(4) < *first; }()"
    ));
    {
        auto reader = ASSERT_NIL_P(this->spool->open_shared_reader(keys[0]));
        const auto drainer = ASSERT_NIL_P(core->open_writer(
            {.channels = {1},
             .start = time(4),
             .subject = control::testutil::writer_subject(
                 {.key = "drainer", .name = "drainer"}
             ),
             .mode = synnax::framer::PersistOnly},
            nullptr
        ));
        while (true) {
            auto fr = ASSERT_NIL_P(reader->read());
            if (!fr) break;
            ASSERT_NIL(drainer->write(*fr));
        }
        EXPECT_NIL(drainer->commit());
    }
    ASSERT_NIL(this->spool->remove(keys[0]));
    ASSERT_TRUE(awaited(
        [&] { return same(core->values().size(), 9); },
        "core->values().size() == 9"
    ));
    ASSERT_EQ(core->values(), (std::vector<float>{1, 2, 3, 4, 5, 6, 7, 8, 9}));
    ASSERT_EQ(core->refusals, 0);
    ASSERT_NIL(giver.close());
    ASSERT_EQ(giver.dropped().total(), 0);
    ASSERT_TRUE(this->spool->order().empty());
}

namespace {
/// @returns each time of fr as its group and its first sample.
std::vector<std::pair<std::uint32_t, std::int64_t>>
times_of(const x::telem::Frame &fr) {
    std::vector<std::pair<std::uint32_t, std::int64_t>> out;
    if (fr.times == nullptr) return out;
    for (const auto &t: *fr.times)
        out.emplace_back(t.group, t.series.at<std::int64_t>(0));
    return out;
}

/// @returns a frame of value on channels 1, 2, and 3, as a local writer of the time
/// groups {1}, {2}, and {3} publishes it, with the time t + i for group i.
x::telem::Frame three_groups(const float value, const x::telem::Timestamp t) {
    x::telem::Frame fr(3);
    for (const synnax::channel::Key key: {1, 2, 3})
        fr.emplace(key, x::telem::Series(value));
    fr.groups = std::make_unique<std::vector<std::uint32_t>>(
        std::vector<std::uint32_t>{0, 1, 2}
    );
    for (std::uint32_t g = 0; g < 3; g++)
        fr.emplace_time(g, x::telem::Series(t + x::telem::TimeSpan(g)));
    return fr;
}

/// @returns a frame of value on channels 1, 2, and 3, as a local writer of the time
/// groups {1, 2} and {3} publishes it, with the time t for both groups.
x::telem::Frame two_groups(const float value, const x::telem::Timestamp t) {
    x::telem::Frame fr(3);
    for (const synnax::channel::Key key: {1, 2, 3})
        fr.emplace(key, x::telem::Series(value));
    fr.groups = std::make_unique<std::vector<std::uint32_t>>(
        std::vector<std::uint32_t>{0, 0, 1}
    );
    fr.emplace_time(0, x::telem::Series(t));
    fr.emplace_time(1, x::telem::Series(t));
    return fr;
}

/// @returns the header of a segment of float32 channels 1, 2, and 3 in time_groups.
spool::Header
grouped_header(const std::vector<std::vector<std::uint32_t>> &time_groups) {
    return {
        .cluster = x::uuid::create(),
        .channels = {1, 2, 3},
        .data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T, x::telem::FLOAT32_T},
        .task = x::uuid::create(),
        .time_groups = time_groups,
    };
}

/// @returns the times of each frame in the closed segments of spool, oldest first.
std::vector<std::vector<std::pair<std::uint32_t, std::int64_t>>>
spooled_times(spool::Spool &spool) {
    std::vector<std::vector<std::pair<std::uint32_t, std::int64_t>>> out;
    for (const auto key: spool.segments()) {
        const auto [reader, err] = spool.open_reader(key);
        EXPECT_NIL(err);
        if (err) return out;
        while (true) {
            auto [fr, read_err] = reader->read();
            EXPECT_NIL(read_err);
            if (read_err || !fr.has_value()) break;
            out.push_back(times_of(*fr));
        }
    }
    return out;
}

/// @brief a Core that takes the time of each time group of its writers, and refuses a
/// write whose time for the group of channel 1 is before held.
class TimedCore final : public ::driver::pipeline::WriterFactory {
public:
    /// @brief the channels of a frame that one time of the frame stamps.
    struct Taken {
        std::vector<std::uint32_t> keys;
        std::int64_t time;

        bool operator==(const Taken &) const = default;
    };

private:
    std::mutex mu;
    std::vector<Taken> taken_times;
    std::vector<synnax::framer::WriterConfig> opened;

    class Writer final : public ::driver::pipeline::Writer {
        TimedCore &core;
        std::vector<std::vector<synnax::channel::Key>> groups;

        /// @returns the times of the frame.
        [[nodiscard]] std::vector<x::telem::GroupTime>
        times_of(const x::telem::Frame &fr) const {
            std::vector<x::telem::GroupTime> times;
            if (fr.times != nullptr)
                for (const auto &t: *fr.times)
                    times.push_back(
                        {.group = t.group, .series = t.series.shallow_copy()}
                    );
            return times;
        }

    public:
        Writer(TimedCore &core, std::vector<std::vector<synnax::channel::Key>> groups):
            core(core), groups(std::move(groups)) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            if (this->core.down) return freighter::UNREACHABLE;
            std::lock_guard lock(this->core.mu);
            const auto times = this->times_of(fr);
            for (const auto &t: times) {
                if (t.group >= this->groups.size())
                    return x::errors::Error(x::errors::VALIDATION, "no time group");
                if (std::ranges::find(this->groups[t.group], synnax::channel::Key{1}) !=
                        this->groups[t.group].end() &&
                    t.series.at<std::int64_t>(0) < this->core.held.load())
                    return x::errors::Error(x::errors::VALIDATION, "held");
            }
            for (const auto &t: times) {
                Taken taken{.keys = {}, .time = t.series.at<std::int64_t>(0)};
                for (const auto key: *fr.channels)
                    if (std::ranges::find(this->groups[t.group], key) !=
                        this->groups[t.group].end())
                        taken.keys.push_back(key);
                this->core.taken_times.push_back(std::move(taken));
            }
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error
        set_authority(const ::driver::pipeline::Authorities &) override {
            if (this->core.down) return freighter::UNREACHABLE;
            return x::errors::NIL;
        }

        [[nodiscard]] x::errors::Error commit() override {
            if (this->core.down) return freighter::UNREACHABLE;
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    /// @brief true while each open and write fails as unreachable.
    std::atomic<bool> down = true;
    /// @brief the time before which the Core refuses the time of channel 1.
    std::atomic<std::int64_t> held = 0;

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        if (this->down) return {nullptr, freighter::UNREACHABLE};
        {
            std::lock_guard lock(this->mu);
            this->opened.push_back(config);
        }
        return {std::make_unique<Writer>(*this, config.time_groups), x::errors::NIL};
    }

    /// @returns the configs of the writers that opened, in order.
    std::vector<synnax::framer::WriterConfig> configs() {
        std::lock_guard lock(this->mu);
        return this->opened;
    }

    /// @returns the times that the Core took, in order.
    std::vector<Taken> taken() {
        std::lock_guard lock(this->mu);
        return this->taken_times;
    }
};
}

/// @brief it should copy the time, the writer, and the groups of a frame into a spent
/// frame that it fills for a copy.
TEST(ForwarderTest, CopiesTheTimeOfAFrameIntoASpentFrame) {
    const auto server = factory();
    // A commit after each frame confirms that the Core took it.
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}, .time_groups = {{1}, {2}, {3}}},
        {.commit_frames = 1}
    );
    const auto base = x::telem::Timestamp(1000);
    for (int i = 0; i < 6; i++) {
        auto fr = three_groups(
            static_cast<float>(i),
            base + x::telem::TimeSpan(10 * static_cast<std::int64_t>(i))
        );
        fr.writer = 7;
        const auto &copied = fr;
        ASSERT_NIL(forwarder.write(copied));
        if (i == 2) {
            ASSERT_TRUE(awaited(
                [&] { return same(server->writes->size(), 3); },
                "server->writes->size() == 3"
            ));
        }
    }
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writes->size(), 6);
    for (size_t i = 0; i < 6; i++) {
        const auto &sent = server->writes->at(i);
        const auto t = 1000 + 10 * static_cast<std::int64_t>(i);
        EXPECT_EQ(
            times_of(sent),
            (std::vector<std::pair<std::uint32_t, std::int64_t>>{
                {0, t},
                {1, t + 1},
                {2, t + 2},
            })
        );
        EXPECT_EQ(sent.writer, 7);
        ASSERT_NE(sent.groups, nullptr);
        EXPECT_EQ(*sent.groups, (std::vector<std::uint32_t>{0, 1, 2}));
    }
}

/// @brief it should give back a spent frame with no groups and no writer, so a frame
/// filled again by emplace keeps the time of each group through the filter.
TEST(ForwarderTest, GivesBackASpentFrameWithNoGroups) {
    const auto server = factory();
    // No frame goes to the Core before the first write returns, so that write has none
    // to give back.
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}, .time_groups = {{1}, {2}, {3}}},
        {.commit_frames = 1}
    );
    auto fr = three_groups(0, x::telem::Timestamp(1000));
    fr.writer = 7;
    const auto err = forwarder.write(fr);
    gate.set_value();
    ASSERT_NIL(err);
    ASSERT_EQ(fr.channels, nullptr);
    ASSERT_TRUE(awaited(
        [&] { return same(server->writes->size(), 1); },
        "server->writes->size() == 1"
    ));
    int written = 1;
    const auto write = [&] {
        if (fr.channels == nullptr) {
            fr = three_groups(
                static_cast<float>(written),
                x::telem::Timestamp(1000 + written)
            );
            fr.writer = 7;
        } else {
            for (const synnax::channel::Key key: {1, 2, 3})
                fr.emplace(key, x::telem::Series(static_cast<float>(written)));
            fr.emplace_time(0, x::telem::Series(x::telem::Timestamp(1000 + written)));
        }
        written++;
        EXPECT_NIL(forwarder.write(fr));
        fr.clear();
        return fr.channels != nullptr;
    };
    ASSERT_TRUE(awaited([&] { return write(); }, "write()"));
    EXPECT_EQ(fr.groups, nullptr);
    EXPECT_EQ(fr.writer, 0);
    fr.emplace(1, x::telem::Series(99.0f));
    EXPECT_EQ(fr.groups, nullptr);
    fr.emplace_time(0, x::telem::Series(x::telem::Timestamp(5000)));
    const auto kept = fr.keep([](const std::uint32_t) { return true; });
    EXPECT_EQ(
        times_of(kept),
        (std::vector<std::pair<std::uint32_t, std::int64_t>>{{0, 5000}})
    );
    ASSERT_NIL(forwarder.close());
}

/// @brief it should count the bytes of the time of each group of a queued frame.
TEST(ForwarderTest, CountsTheBytesOfTimesInItsQueue) {
    const auto server = factory(
        std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
    );
    constexpr size_t frame_size = FRAME_OVERHEAD + 2 * SERIES_OVERHEAD + sizeof(float) +
                                  sizeof(std::int64_t);
    Forwarder forwarder(
        server,
        {.channels = {1}, .time_groups = {{1}}},
        {.budget = std::make_shared<Budget>(10 * frame_size),
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    for (int i = 0; i < 15; i++) {
        auto fr = frame(static_cast<float>(i));
        fr.emplace_time(0, x::telem::Series(x::telem::Timestamp(i + 1)));
        ASSERT_NIL(forwarder.write(fr));
    }
    ASSERT_EQ(forwarder.dropped().full, 5);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should keep the time of each group of the frames that it spools around
/// an authority change and a close.
TEST_F(ForwarderSpoolTest, KeepsTheTimesOfFramesSpooledAroundAnAuthorityChange) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}, .time_groups = {{1}, {2}, {3}}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = fixed_header(grouped_header({{1}, {2}, {3}}))}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 4; i++) {
        if (i == 2)
            ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {200}}));
        const auto fr = three_groups(
            static_cast<float>(i),
            x::telem::Timestamp(1000 + 10 * i)
        );
        ASSERT_NIL(forwarder.write(fr));
    }
    ASSERT_NIL(forwarder.close());
    const auto times = spooled_times(*this->spool);
    ASSERT_EQ(times.size(), 4);
    for (size_t i = 0; i < 4; i++) {
        const auto t = 1000 + 10 * static_cast<std::int64_t>(i);
        EXPECT_EQ(
            times[i],
            (std::vector<std::pair<std::uint32_t, std::int64_t>>{
                {0, t},
                {1, t + 1},
                {2, t + 2},
            })
        );
    }
}

/// @brief it should send an outage through a backlog writer on the time groups that
/// the authority filter kept, with each time at the position of its group in that
/// writer.
TEST_F(ForwarderSpoolTest, SendsTheKeptTimeGroupsOfAnOutageThroughTheBacklogWriter) {
    const auto server = factory({freighter::UNREACHABLE});
    const auto dropping = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}, .time_groups = {{1}, {2}, {3}}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = fixed_header(grouped_header({{1}, {2}, {3}})),
         .filter = [dropping](const x::telem::Frame &fr) {
             return fr.keep([&](const std::uint32_t key) {
                 return key != 2 || !dropping->load();
             });
         }}
    );
    ASSERT_TRUE(awaited(
        [&] { return same(server->writer_opens.load(), 1); },
        "server->writer_opens.load() == 1"
    ));
    for (int i = 0; i < 3; i++) {
        if (i == 1) *dropping = true;
        ASSERT_NIL(forwarder.write(
            three_groups(static_cast<float>(i), x::telem::Timestamp(1000 + 10 * i))
        ));
    }
    ASSERT_TRUE(forwarder.retry());
    ASSERT_TRUE(awaited(
        [&] { return same(server->persisted->size(), 3); },
        "server->persisted->size() == 3"
    ));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persist_only_configs.size(), 2);
    EXPECT_EQ(
        server->persist_only_configs.at(0).time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{{1}, {2}, {3}})
    );
    EXPECT_EQ(
        server->persist_only_configs.at(1).time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{{1}, {3}})
    );
    EXPECT_EQ(
        times_of(server->persisted->at(0)),
        (std::vector<std::pair<std::uint32_t, std::int64_t>>{
            {0, 1000},
            {1, 1001},
            {2, 1002},
        })
    );
    for (int i = 1; i < 3; i++) {
        const auto t = 1000 + 10 * static_cast<std::int64_t>(i);
        EXPECT_EQ(
            *server->persisted->at(i).channels,
            (std::vector<synnax::channel::Key>{1, 3})
        );
        EXPECT_EQ(
            times_of(server->persisted->at(i)),
            (std::vector<std::pair<std::uint32_t, std::int64_t>>{{0, t}, {1, t + 2}})
        );
    }
}

/// @brief it should send the queued frames that the authority filter cut before its
/// first open through a writer on the time groups they keep, with each time at the
/// position of its group in that writer.
TEST_F(ForwarderSpoolTest, SendsTheKeptTimeGroupsOfQueuedFramesThroughAWriter) {
    const auto server = factory();
    std::promise<void> opened;
    server->open_gate = opened.get_future().share();
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}, .time_groups = {{1}, {2}, {3}}},
        {.budget = std::make_shared<Budget>(size_t{64} << 20),
         .spool = this->spool,
         .segment_header = fixed_header(grouped_header({{1}, {2}, {3}})),
         .filter = [](const x::telem::Frame &fr) {
             return fr.keep([](const std::uint32_t key) { return key != 2; });
         }}
    );
    std::once_flag once;
    const auto open = [&] { std::call_once(once, [&] { opened.set_value(); }); };
    x::defer::defer release(open);
    ASSERT_NIL(forwarder.write(three_groups(0, x::telem::Timestamp(1000))));
    open();
    ASSERT_TRUE(awaited(
        [&] { return same(server->persisted->size(), 1); },
        "server->persisted->size() == 1"
    ));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persist_only_configs.size(), 1);
    EXPECT_EQ(
        server->persist_only_configs.at(0).time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{{1}, {3}})
    );
    const auto &sent = server->persisted->at(0);
    EXPECT_EQ(*sent.channels, (std::vector<synnax::channel::Key>{1, 3}));
    EXPECT_EQ(
        times_of(sent),
        (std::vector<std::pair<std::uint32_t, std::int64_t>>{{0, 1000}, {1, 1002}})
    );
}

/// @brief it should send the times of the segments that its task left before a
/// restart, and claim no segment whose time groups have another order.
TEST_F(ForwarderSpoolTest, ReplaysTheTimesOfAHeldSegment) {
    const auto header = grouped_header({{1, 2}, {3}});
    auto reordered = header;
    reordered.time_groups = {{3}, {1, 2}};
    // The segment that the forwarder does not claim holds later frames, so the
    // order of the spool does not hold the replay behind it.
    for (const auto &[h, start]:
         {std::pair{header, 1000}, std::pair{reordered, 3000}}) {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(h));
        for (int i = 0; i < 2; i++)
            ASSERT_NIL(writer->write(
                two_groups(static_cast<float>(i), x::telem::Timestamp(start + 10 * i))
            ));
        ASSERT_NIL(writer->close());
    }
    const auto server = factory();
    Forwarder forwarder(
        server,
        {.channels = {1, 2, 3}, .time_groups = {{1, 2}, {3}}},
        {.spool = this->spool, .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(two_groups(5, x::telem::Timestamp(5000))));
    ASSERT_TRUE(awaited(
        [&] { return same(server->persisted->size(), 2); },
        "server->persisted->size() == 2"
    ));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persist_only_configs.size(), 1);
    EXPECT_EQ(
        server->persist_only_configs.at(0).time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{{1, 2}, {3}})
    );
    for (int i = 0; i < 2; i++) {
        const auto &sent = server->persisted->at(i);
        const auto t = 1000 + 10 * static_cast<std::int64_t>(i);
        EXPECT_EQ(*sent.channels, (std::vector<synnax::channel::Key>{1, 2, 3}));
        EXPECT_EQ(
            times_of(sent),
            (std::vector<std::pair<std::uint32_t, std::int64_t>>{{0, t}, {1, t}})
        );
    }
    ASSERT_EQ(this->spool->segments().size(), 1);
    const auto left = ASSERT_NIL_P(
        this->spool->open_reader(this->spool->segments()[0])
    );
    EXPECT_EQ(left->header.time_groups, reordered.time_groups);
}

/// @brief it should claim no segment that holds samples in another unit or data type
/// than its writer names, so the drainer sends them as they were written, and claim one
/// from before channels had units as one with no unit.
TEST_F(ForwarderSpoolTest, ClaimsOnlySegmentsInItsUnitsAndTypes) {
    const auto header = task_header();
    auto no_unit = header;
    no_unit.unit_keys = {0};
    auto other_unit = header;
    other_unit.unit_keys = {4};
    auto other_type = header;
    other_type.data_types = {x::telem::INT32_T};
    write_segment(*this->spool, header, 1);
    {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(other_unit));
        ASSERT_NIL(writer->write(stamped(100)));
        ASSERT_NIL(writer->close());
    }
    {
        auto series = x::telem::Series(std::int32_t{200});
        series.time_range = {stamp(200), stamp(200) + x::telem::TimeSpan(1)};
        x::telem::Frame fr;
        fr.emplace(1, std::move(series));
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(other_type));
        ASSERT_NIL(writer->write(fr));
        ASSERT_NIL(writer->close());
    }
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = fixed_header(no_unit)}
    );
    ASSERT_NIL(forwarder.write(stamped(300)));
    ASSERT_AWAITED_AT_LEAST(server->written.load(), 2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), std::vector<float>{0});
    const auto left = this->spool->segments();
    ASSERT_EQ(left.size(), 2);
    const auto in_unit = ASSERT_NIL_P(this->spool->open_reader(left[0]));
    EXPECT_EQ(in_unit->header.unit_keys, other_unit.unit_keys);
    const auto in_type = ASSERT_NIL_P(this->spool->open_reader(left[1]));
    EXPECT_EQ(in_type->header.data_types, other_type.data_types);
}

/// @brief it should claim no segment in another unit than its writer names when only a
/// text names both units.
TEST_F(ForwarderSpoolTest, ClaimsOnlySegmentsInTheTextOfItsUnit) {
    auto kpa = task_header();
    kpa.unit_keys = {x::unit::NAMED_KEY};
    kpa.unit_texts = {{1, "kPa"}};
    auto bar = kpa;
    bar.unit_texts = {{1, "bar"}};
    write_segment(*this->spool, kpa, 1);
    {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(bar));
        ASSERT_NIL(writer->write(stamped(100)));
        ASSERT_NIL(writer->close());
    }
    const auto server = std::make_shared<GatedFactory>();
    server->allow(1000);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.spool = this->spool, .segment_header = fixed_header(kpa)}
    );
    ASSERT_NIL(forwarder.write(stamped(300)));
    ASSERT_AWAITED_AT_LEAST(server->written.load(), 2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->persisted_values(), std::vector<float>{0});
    const auto left = this->spool->segments();
    ASSERT_EQ(left.size(), 1);
    const auto in_bar = ASSERT_NIL_P(this->spool->open_reader(left[0]));
    EXPECT_EQ(in_bar->header.unit_texts, bar.unit_texts);
}

/// @brief it should name the unit that each spooled channel was written in for the
/// writer of the backlog, also no unit, so a unit that the channel gets in the outage
/// does not change what the spooled samples mean.
TEST_F(ForwarderSpoolTest, NamesTheUnitsOfItsSegmentsForTheBacklog) {
    const auto core = std::make_shared<TimedCore>();
    auto header = grouped_header({{1, 2}, {3}});
    header.unit_keys = {0, 0, 4};
    const synnax::channel::Unit psi{.key = 4, .text = "psi"};
    Forwarder forwarder(
        core,
        {.channels = {1, 2, 3},
         .subject = TASK,
         .time_groups = {{1, 2}, {3}},
         .units = {{3, psi}}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = fixed_header(header)}
    );
    ASSERT_NIL(forwarder.write(two_groups(1, x::telem::Timestamp(1000))));
    ASSERT_TRUE(
        awaited([&] { return marked(*this->spool, 1); }, "marked(*this->spool, 1)")
    );
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_TRUE(awaited(
        [&] { return same(core->taken().size(), 2); },
        "core->taken().size() == 2"
    ));
    ASSERT_NIL(forwarder.close());
    const auto configs = core->configs();
    const auto backlog = std::ranges::find_if(configs, [](const auto &config) {
        return config.mode == synnax::framer::PersistOnly;
    });
    ASSERT_NE(backlog, configs.end());
    EXPECT_EQ(backlog->units, (synnax::framer::Units{{1, {}}, {2, {}}, {3, psi}}));
}

/// @brief it should send a refused replayed frame again one time group at a time, and
/// read the stored data of a group by a channel of the group.
TEST_F(ForwarderSpoolTest, SplitsARefusedFrameByTimeGroup) {
    const auto core = std::make_shared<TimedCore>();
    auto reads = std::make_shared<x::sync::List<std::vector<std::uint32_t>>>();
    Forwarder forwarder(
        core,
        {.channels = {1, 2, 3}, .subject = TASK, .time_groups = {{1, 2}, {3}}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .spool = this->spool,
         .segment_header = fixed_header(grouped_header({{1, 2}, {3}})),
         .read_stored =
             [reads](
                 const std::vector<std::uint32_t> &groups,
                 x::telem::Timestamp,
                 const std::shared_ptr<freighter::Canceler> &
             ) -> std::pair<std::optional<x::telem::TimeRange>, x::errors::Error> {
             reads->push_back(groups);
             return {std::nullopt, x::errors::NIL};
         }}
    );
    const auto base = x::telem::Timestamp::now() - x::telem::SECOND * 10;
    const auto time = [&](const int i) {
        return (base + x::telem::MILLISECOND * i).nanoseconds();
    };
    for (int i = 1; i <= 3; i++)
        ASSERT_NIL(forwarder.write(
            two_groups(static_cast<float>(i), base + x::telem::MILLISECOND * i)
        ));
    ASSERT_TRUE(
        awaited([&] { return marked(*this->spool, 1); }, "marked(*this->spool, 1)")
    );
    core->held = time(2);
    core->down = false;
    ASSERT_TRUE(forwarder.retry());
    ASSERT_TRUE(awaited(
        [&] { return same(core->taken().size(), 5); },
        "core->taken().size() == 5"
    ));
    ASSERT_NIL(forwarder.close());
    using Taken = TimedCore::Taken;
    EXPECT_EQ(
        core->taken(),
        (std::vector<Taken>{
            {.keys = {3}, .time = time(1)},
            {.keys = {1, 2}, .time = time(2)},
            {.keys = {3}, .time = time(2)},
            {.keys = {1, 2}, .time = time(3)},
            {.keys = {3}, .time = time(3)},
        })
    );
    EXPECT_EQ(forwarder.dropped().refused, 1);
    ASSERT_EQ(reads->size(), 1);
    EXPECT_EQ(reads->at(0), std::vector<std::uint32_t>{1});
    ASSERT_TRUE(this->spool->segments().empty());
}

namespace {
/// @brief a Core that gives channel 1 to a writer named "holder" after each authority
/// change that it confirms, or fails the change once lost.
class ConfirmingFactory final : public ::driver::pipeline::WriterFactory {
    class Writer final : public ::driver::pipeline::Writer {
        ConfirmingFactory &factory;

    public:
        explicit Writer(ConfirmingFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            this->factory.ops.push_back("write");
            return x::errors::NIL;
        }

        std::
            pair<std::vector<x::control::State<synnax::channel::Key>>, x::errors::Error>
            confirm_authority(const ::driver::pipeline::Authorities &) override {
            this->factory.ops.push_back("confirm");
            if (this->factory.lost) return {{}, freighter::UNREACHABLE};
            return {
                {{.subject = {.name = "holder"}, .resource = 1, .authority = 200}},
                x::errors::NIL
            };
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    const bool lost;
    /// @brief the calls to the writer and on_holders, in order.
    x::sync::List<std::string> ops;

    explicit ConfirmingFactory(const bool lost): lost(lost) {}

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }

    /// @returns a copy of ops.
    [[nodiscard]] std::vector<std::string> calls() const {
        const auto all = this->ops.snapshot();
        return {all.begin(), all.end()};
    }

    /// @brief records the names of the holders in ops.
    [[nodiscard]] OnHolders record() {
        return [this](const auto &holders) {
            for (const auto &state: holders)
                this->ops.push_back(state.subject.name);
        };
    }
};
}

/// @brief it should pass the holders on once the Core confirms an authority change, in
/// order with the frames around it.
TEST(ForwarderTest, GivesTheHoldersAfterAConfirmedAuthorityChange) {
    const auto server = std::make_shared<ConfirmingFactory>(false);
    Forwarder forwarder(server, {.channels = {1}});
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.set_authority(
        {.keys = {1}, .authorities = {200}},
        nullptr,
        server->record()
    ));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.close());
    const std::vector<std::string> want{"write", "confirm", "holder", "write"};
    ASSERT_EQ(server->calls(), want);
}

/// @brief it should give no holders when the Core is lost before it confirms.
TEST(ForwarderTest, GivesNoHoldersWhenTheCoreIsLost) {
    const auto server = std::make_shared<ConfirmingFactory>(true);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR}}
    );
    ASSERT_NIL(forwarder.set_authority(
        {.keys = {1}, .authorities = {200}},
        nullptr,
        server->record()
    ));
    ASSERT_EVENTUALLY_EQ(server->ops.size(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->calls(), std::vector<std::string>{"confirm"});
}
}
