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
#include <filesystem>
#include <fstream>
#include <functional>
#include <future>
#include <memory>
#include <set>
#include <sstream>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/spool/drainer.h"

namespace driver::spool {
class DrainerTest : public ::testing::Test {
protected:
    std::filesystem::path dir;
    std::shared_ptr<Spool> spool;
    std::shared_ptr<synnax::Synnax> client;
    x::uuid::UUID cluster;
    synnax::channel::Channel data;

    void SetUp() override {
        this->dir = std::filesystem::temp_directory_path() /
                    ("drainer_test_" + x::uuid::create().to_string());
        this->spool = ASSERT_NIL_P(Spool::open({.dir = this->dir}));
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->cluster = ASSERT_NIL_P(
            x::uuid::UUID::parse(this->client->connectivity->check().cluster_key)
        );
        this->data = create_stored_channel(*this->client);
    }

    void TearDown() override {
        this->spool = nullptr;
        std::filesystem::remove_all(this->dir);
    }

    /// @brief closes the spool and opens it again with cfg, as after a restart.
    void reopen(Config cfg = {}) {
        this->spool = nullptr;
        cfg.dir = this->dir;
        this->spool = ASSERT_NIL_P(Spool::open(std::move(cfg)));
    }

    /// @returns the config of a drainer of the spool that polls and retries fast.
    [[nodiscard]] DrainerConfig config() const {
        return {
            .spool = this->spool,
            .client = this->client,
            .cluster = this->cluster,
            .poll_interval = x::telem::MILLISECOND * 5,
            .retry = {.base_interval = x::telem::MILLISECOND * 5},
        };
    }

    [[nodiscard]] Header header(const x::uuid::UUID &cluster) const {
        return {
            .cluster = cluster,
            .channels = {this->data.key},
            .data_types = {x::telem::FLOAT32_T},
            .subject = {.name = "drainer_test"},
            .time_groups = {{this->data.key}},
        };
    }

    /// @brief writes a closed segment with one frame at each of the times.
    void write_segment(
        const std::vector<x::telem::Timestamp> &times,
        const Header &header
    ) const {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (const auto &t: times)
            ASSERT_NIL(writer->write(frame_at(this->data, t, 1.5f)));
        ASSERT_NIL(writer->close());
    }

    void write_segment(
        const std::vector<x::telem::Timestamp> &times,
        const x::uuid::UUID &cluster
    ) const {
        this->write_segment(times, this->header(cluster));
    }

    void write_segment(const std::vector<x::telem::Timestamp> &times) const {
        this->write_segment(times, this->cluster);
    }

    /// @brief changes one byte of the last frame of the only segment, which is closed.
    void damage_last_frame() const {
        const auto key = this->spool->segments().at(0);
        std::fstream file(
            this->dir / (std::to_string(key) + ".seg"),
            std::ios::in | std::ios::out | std::ios::binary
        );
        file.seekg(-20, std::ios::end);
        const auto byte = file.get();
        file.seekp(-20, std::ios::end);
        file.put(static_cast<char>(byte ^ 0xFF));
        ASSERT_TRUE(file.good());
    }

    /// @brief the length of a text that is over 32 MiB, so the Core receives no message
    /// with it.
    static constexpr std::size_t TOO_LONG_TEXT = 34'000'000;

    /// @brief a channel key that the Core does not have, as after a delete.
    static constexpr std::uint32_t DELETED = 0x7FFFFFF0;

    /// @brief writes a closed segment with one frame at each of the times, which also
    /// holds two samples of DELETED.
    void write_deleted_segment(const std::vector<x::telem::Timestamp> &times) const {
        const auto writer = ASSERT_NIL_P(
            this->spool->open_writer(this->timed_header({{this->data.key, DELETED}}))
        );
        for (const auto &t: times) {
            auto fr = frame_at(this->data, t, 1.5f);
            fr.emplace(DELETED, x::telem::Series(std::vector{2.5f, 3.5f}));
            ASSERT_NIL(writer->write(fr));
        }
        ASSERT_NIL(writer->close());
    }

    /// @brief a frame to spool, with the channels that the authority filter dropped
    /// from it.
    struct Spooled {
        x::telem::Frame frame;
        std::vector<std::uint32_t> dropped;

        Spooled(x::telem::Frame frame, std::vector<std::uint32_t> dropped):
            frame(std::move(frame)), dropped(std::move(dropped)) {}

        Spooled(const Spooled &other):
            frame(other.frame.shallow_copy()), dropped(other.dropped) {}
    };

    /// @brief writes the frames to one closed segment of header.
    void write_spooled(const Header &header, const std::vector<Spooled> &frames) const {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (const auto &[frame, dropped]: frames)
            ASSERT_NIL(writer->write(frame, dropped));
        ASSERT_NIL(writer->close());
    }

    /// @returns a frame with value on ch, and t as the time of the first group.
    static x::telem::Frame frame_at(
        const synnax::channel::Channel &ch,
        const x::telem::Timestamp t,
        const float value
    ) {
        x::telem::Frame fr;
        fr.emplace(ch.key, x::telem::Series(value));
        fr.emplace_time(0, x::telem::Series(t));
        return fr;
    }

    /// @returns the header of a segment of float channels in groups.
    [[nodiscard]] Header
    timed_header(const std::vector<std::vector<std::uint32_t>> &groups) const {
        auto header = this->header(this->cluster);
        header.channels.clear();
        for (const auto &group: groups)
            header.channels.insert(header.channels.end(), group.begin(), group.end());
        header.data_types.assign(header.channels.size(), x::telem::FLOAT32_T);
        header.time_groups = groups;
        return header;
    }

    /// @returns a frame of two time groups: value on data at t, and value plus 10 on
    /// other 500 ms later.
    [[nodiscard]] Spooled split_frame(
        const synnax::channel::Channel &other,
        const x::telem::Timestamp t,
        const float value
    ) const {
        x::telem::Frame fr(2);
        fr.emplace(this->data.key, x::telem::Series(value));
        fr.emplace(other.key, x::telem::Series(value + 10));
        fr.emplace_time(0, x::telem::Series(t));
        fr.emplace_time(1, x::telem::Series(t + x::telem::MILLISECOND * 500));
        return {std::move(fr), {}};
    }

    /// @returns a frame to spool with value on each channel of groups, and t as the
    /// time of each group.
    static Spooled timed_frame(
        const std::vector<std::vector<std::uint32_t>> &groups,
        const x::telem::Timestamp t,
        const float value
    ) {
        x::telem::Frame fr;
        for (std::size_t g = 0; g < groups.size(); g++) {
            for (const auto key: groups[g])
                fr.emplace(key, x::telem::Series(value));
            fr.emplace_time(static_cast<std::uint32_t>(g), x::telem::Series(t));
        }
        return {std::move(fr), {}};
    }

    /// @brief stores value at each of times on channels through a live writer.
    void store_timed(
        const std::vector<std::uint32_t> &channels,
        const std::vector<x::telem::Timestamp> &times,
        const float value
    ) const {
        auto writer = ASSERT_NIL_P(this->client->telem.open_writer(
            timed_writer_config(channels, times.front(), "live")
        ));
        x::telem::Frame fr;
        for (const auto key: channels)
            fr.emplace(key, x::telem::Series(std::vector(times.size(), value)));
        fr.emplace_time(0, x::telem::Series(times));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    }

    /// @returns the values of ch, whose samples are a T, that the Core stored in
    /// bounds.
    template<typename T = float>
    [[nodiscard]] std::vector<T> stored(
        const synnax::channel::Channel &ch,
        const x::telem::TimeRange &bounds
    ) const {
        std::vector<T> values;
        auto iter = ASSERT_NIL_P(
            this->client->telem.open_iterator({.channels = {ch.key}, .bounds = bounds})
        );
        auto ok = ASSERT_NIL_P(iter.seek_ge(bounds.start));
        while (ok) {
            ok = ASSERT_NIL_P(iter.next());
            for (std::size_t i = 0; i < iter.value.size(); i++) {
                if (iter.value.channels->at(i) != ch.key) continue;
                const auto &series = iter.value.series->at(i);
                for (std::size_t j = 0; j < series.size(); j++)
                    values.push_back(series.at<T>(static_cast<int>(j)));
            }
        }
        EXPECT_NIL(iter.close());
        return values;
    }

    /// @brief stores one frame with a sample at each of times in the Core through a
    /// live writer.
    void store(const std::vector<x::telem::Timestamp> &times) const {
        this->store_timed({this->data.key}, times, 1.5f);
    }

    /// @brief stores samples a millisecond before and after t, so a frame at t
    /// overlaps stored data that holds no sample at t.
    void store_around(const x::telem::Timestamp t) const {
        this->store({t - x::telem::MILLISECOND, t + x::telem::MILLISECOND});
    }

    /// @brief opens the spool again with a disk that counts each sync of a file in
    /// syncs, from zero.
    void count_syncs(const std::shared_ptr<std::atomic<std::size_t>> &syncs) {
        this->reopen({
            .disk = {
                .sync = [syncs](const x::fs::File &file) {
                    syncs->fetch_add(1);
                    return file.sync();
                },
            },
        });
        syncs->store(0);
    }

    /// @brief opens the spool again with a hook that calls fn on the drain thread when
    /// the first commit of the segment creates its read offset file.
    void on_first_commit(const std::uint64_t key, std::function<void()> fn) {
        this->reopen({
            .on_create = [name = std::to_string(key) + ".offset",
                          fn = std::move(fn)](const std::filesystem::path &path) {
                if (path.filename() == name) fn();
                return x::errors::NIL;
            },
        });
    }

    /// @brief opens the spool again with a hook that fails the first commit of the
    /// segment.
    /// @returns a flag that is true once the commit failed.
    std::shared_ptr<std::atomic<bool>> fail_first_commit(const std::uint64_t key) {
        auto failed = std::make_shared<std::atomic<bool>>(false);
        this->reopen({
            .on_create = [name = std::to_string(key) + ".offset",
                          failed](const std::filesystem::path &path) {
                if (path.filename() != name || failed->exchange(true))
                    return x::errors::NIL;
                return x::errors::Error("test.disk", "disk failed");
            },
        });
        return failed;
    }

    /// @brief the most that drained waits. It is far above any slow runner, so only a
    /// stall reaches it, and it ends well before the Bazel test timeout.
    static constexpr std::chrono::seconds DRAIN_LIMIT{120};

    /// @brief waits until the spool holds no segment. A stall fails after DRAIN_LIMIT
    /// with the segments left and, given draining, the frames that it lost.
    [[nodiscard]] ::testing::AssertionResult
    drained(Drainer *draining = nullptr) const {
        return x::testutil::eventually(
            [this] { return this->spool->segments().empty(); },
            [this, draining] {
                std::stringstream ss;
                ss << "the spool did not drain in " << DRAIN_LIMIT.count()
                   << " s; segments left:";
                for (const auto key: this->spool->segments())
                    ss << " " << key;
                if (draining != nullptr)
                    ss << "; lost frames: " << draining->lost().frames;
                return ss.str();
            },
            DRAIN_LIMIT,
            std::chrono::milliseconds(1)
        );
    }

    [[nodiscard]] std::unique_ptr<Drainer>
    drainer(const x::telem::TimeSpan retry = x::telem::MILLISECOND * 5) const {
        auto cfg = this->config();
        cfg.retry.base_interval = retry;
        return std::make_unique<Drainer>(std::move(cfg));
    }

    /// @brief drains the spool, then stops the drainer. The drainer removes a segment
    /// before it counts the loss, but it reports the loss before it stops.
    /// @returns the losses that the drainer reported.
    [[nodiscard]] Losses reported_losses() const {
        Losses reported;
        auto cfg = this->config();
        cfg.on_loss = [&reported](const Losses &lost, const std::vector<BadSegment> &) {
            reported = lost;
        };
        {
            Drainer drainer(std::move(cfg));
            EXPECT_TRUE(this->drained(&drainer));
        }
        return reported;
    }

    /// @returns 50 times a millisecond apart, from an hour ago.
    static std::vector<x::telem::Timestamp> outage_times() {
        const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
        std::vector<x::telem::Timestamp> times;
        times.reserve(50);
        for (int i = 0; i < 50; i++)
            times.push_back(start + i * x::telem::MILLISECOND);
        return times;
    }

    /// @brief writes a closed segment with one frame at each of times. The Core refuses
    /// the frames at the positions in bad, whose samples are more than their times, for
    /// a reason other than an overlap.
    void write_refused_segment(
        const std::vector<x::telem::Timestamp> &times,
        const std::set<std::size_t> &bad
    ) const {
        const auto writer = ASSERT_NIL_P(
            this->spool->open_writer(this->header(this->cluster))
        );
        for (std::size_t i = 0; i < times.size(); i++) {
            x::telem::Frame fr;
            const auto value = static_cast<float>(i);
            fr.emplace(
                this->data.key,
                x::telem::Series(std::vector<float>(bad.contains(i) ? 2 : 1, value))
            );
            fr.emplace_time(0, x::telem::Series(times[i]));
            ASSERT_NIL(writer->write(fr));
        }
        ASSERT_NIL(writer->close());
    }

    /// @returns the values of a segment of write_refused_segment that the Core stores.
    static std::vector<float>
    kept_values(const std::size_t frames, const std::set<std::size_t> &bad) {
        std::vector<float> values;
        for (std::size_t i = 0; i < frames; i++)
            if (!bad.contains(i)) values.push_back(static_cast<float>(i));
        return values;
    }

    /// @returns a drainer that reaches the Core through pipe and commits each
    /// commit_bytes of frames, by default each frame.
    [[nodiscard]] std::unique_ptr<Drainer>
    drainer_through(const CorePipe &pipe, const std::uint64_t commit_bytes = 1) const {
        auto client_cfg = test_client_config();
        client_cfg.host = "127.0.0.1";
        client_cfg.port = pipe.port;
        auto cfg = this->config();
        cfg.client = std::make_shared<synnax::Synnax>(client_cfg);
        cfg.commit_bytes = commit_bytes;
        return std::make_unique<Drainer>(std::move(cfg));
    }

    /// @brief cuts pipe once the drain commits the first segment, and waits for the
    /// drain to empty the spool.
    void cut_during_drain(CorePipe &pipe) const {
        ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
            std::filesystem::exists(this->dir / "0.offset"),
            std::chrono::seconds(10),
            std::chrono::milliseconds(5)
        );
        pipe.cut();
        ASSERT_TRUE(this->drained());
    }

    /// @brief writes three segments, and claims the second for another task during the
    /// drain of the first.
    /// @returns the keys of the segments, and the claimed keys once the claim is done.
    std::pair<std::vector<std::uint64_t>, std::future<std::vector<std::uint64_t>>>
    claim_during_drain() {
        const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
        auto claimed = this->header(this->cluster);
        claimed.task = x::uuid::create();
        this->write_segment({start});
        this->write_segment({start + x::telem::SECOND}, claimed);
        this->write_segment({start + 2 * x::telem::SECOND});
        const auto keys = this->spool->segments();
        auto done = std::make_shared<std::promise<std::vector<std::uint64_t>>>();
        auto future = done->get_future();
        this->on_first_commit(keys.at(0), [this, done, task = claimed.task] {
            done->set_value(this->spool->claim([&](const Header &h) {
                return h.task == task;
            }));
        });
        return {keys, std::move(future)};
    }
};

/// @brief read_times should read the times of the samples that the Core stores of a
/// channel inside the bounds, in order and across writes, and none between them.
TEST_F(DrainerTest, ReadTimesReadsTheTimesInsideTheBounds) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [&](const int seconds) {
        return start + x::telem::SECOND * seconds;
    };
    this->store({at(1), at(2), at(3)});
    this->store({at(10), at(11)});
    const auto read = [&](const x::telem::TimeRange bounds) {
        return read_times(
            this->client->telem,
            {{this->data.key, bounds}},
            {{this->data.key, this->data.data_type}}
        );
    };
    ASSERT_EQ(
        ASSERT_NIL_P(read({at(2), at(11)})),
        (StoredTimes{{this->data.key, {at(2), at(3), at(10)}}})
    );
    ASSERT_TRUE(ASSERT_NIL_P(read({at(4), at(10)}))[this->data.key].empty());
}

/// @brief read_times should not read a time that the Core stores only for another
/// channel of the time group.
TEST_F(DrainerTest, ReadTimesReadsTheTimesOfOneChannelOfAGroup) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto a = create_stored_channel(*this->client);
    const auto b = create_stored_channel(*this->client);
    auto config = timed_writer_config({a.key, b.key}, start, "group");
    config.authorities = {1};
    auto writer = ASSERT_NIL_P(this->client->telem.open_writer(config));
    const std::vector<std::vector<std::uint32_t>> groups{{a.key, b.key}};
    // Another writer controls b, so the Core stores the first frame only on a.
    auto holder = ASSERT_NIL_P(
        this->client->telem.open_writer(timed_writer_config({b.key}, start, "holder"))
    );
    ASSERT_NIL(writer.write(timed_frame(groups, start, 1).frame));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(holder.close());
    const auto next = start + x::telem::SECOND;
    ASSERT_NIL(writer.write(timed_frame(groups, next, 2).frame));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    const x::telem::TimeRange bounds{start, start + x::telem::MINUTE};
    const auto times = ASSERT_NIL_P(read_times(
        this->client->telem,
        {{a.key, bounds}, {b.key, bounds}},
        {{a.key, a.data_type}, {b.key, b.data_type}}
    ));
    ASSERT_EQ(times, (StoredTimes{{a.key, {start, next}}, {b.key, {next}}}));
}

/// @brief read_times should read each of several channels inside its own bounds, also
/// a text channel and one with no sample.
TEST_F(DrainerTest, ReadTimesReadsEachChannelInsideItsOwnBounds) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [&](const int seconds) {
        return start + x::telem::SECOND * seconds;
    };
    const auto number = create_stored_channel(*this->client);
    const auto text = create_stored_channel(*this->client, x::telem::STRING_T);
    const auto empty = create_stored_channel(*this->client);
    const std::vector times{at(1), at(2), at(3)};
    const auto store = [&](const synnax::channel::Key key, x::telem::Series values) {
        auto writer = ASSERT_NIL_P(
            this->client->telem.open_writer(timed_writer_config({key}, at(1)))
        );
        x::telem::Frame fr;
        fr.emplace(key, std::move(values));
        fr.emplace_time(0, x::telem::Series(times));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    };
    store(number.key, x::telem::Series(std::vector<float>{1, 2, 3}));
    store(text.key, x::telem::Series(std::vector<std::string>{"a", "b", "c"}));
    this->store(times);
    auto read = ASSERT_NIL_P(read_times(
        this->client->telem,
        {{this->data.key, {at(1), at(3)}},
         {number.key, {at(2), at(4)}},
         {text.key, {at(3), at(4)}},
         {empty.key, {at(1), at(4)}}},
        {{this->data.key, this->data.data_type},
         {number.key, number.data_type},
         {text.key, text.data_type},
         {empty.key, empty.data_type}}
    ));
    ASSERT_EQ(read[this->data.key], (std::vector{at(1), at(2)}));
    ASSERT_EQ(read[number.key], (std::vector{at(2), at(3)}));
    ASSERT_EQ(read[text.key], std::vector{at(3)});
    ASSERT_TRUE(read[empty.key].empty());
}

/// @brief read_times should read every sample of each channel once when the channels
/// run out one after another, so the read of the rest goes on in larger chunks.
TEST_F(DrainerTest, ReadTimesReadsChannelsOfDifferentLengths) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    StoredTimes stored;
    ChannelBounds all;
    std::unordered_map<std::uint32_t, x::telem::DataType> types;
    for (const int count: {1, 1, 10, 30'000, 60'000, 150'000}) {
        const auto ch = create_stored_channel(*this->client, x::telem::UINT8_T);
        auto &times = stored[ch.key];
        times.reserve(count);
        for (int i = 0; i < count; i++)
            times.push_back(start + i * x::telem::MILLISECOND);
        auto writer = ASSERT_NIL_P(
            this->client->telem.open_writer(timed_writer_config({ch.key}, start))
        );
        x::telem::Frame fr;
        fr.emplace(ch.key, x::telem::Series(std::vector<std::uint8_t>(count, 1)));
        fr.emplace_time(0, x::telem::Series(times));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
        // As in a replay, the range ends right after the last sample.
        all.emplace(
            ch.key,
            x::telem::TimeRange{start, times.back() + x::telem::TimeSpan(1)}
        );
        types.emplace(ch.key, ch.data_type);
    }
    // A failed ASSERT_EQ would print every time.
    ASSERT_TRUE(ASSERT_NIL_P(read_times(this->client->telem, all, types)) == stored);
}

/// @brief read_times should read every sample of text channels, also when the texts of
/// one step are longer than the 4 MiB default of a gRPC message.
TEST_F(DrainerTest, ReadTimesReadsLongTexts) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    StoredTimes stored;
    ChannelBounds all;
    std::unordered_map<std::uint32_t, x::telem::DataType> types;
    const auto store = [&](const std::vector<std::size_t> &lengths) {
        const auto ch = create_stored_channel(*this->client, x::telem::STRING_T);
        auto &times = stored[ch.key];
        auto writer = ASSERT_NIL_P(
            this->client->telem.open_writer(timed_writer_config({ch.key}, start))
        );
        std::vector<std::string> texts;
        std::vector<x::telem::Timestamp> stamps;
        std::size_t size = 0;
        const auto flush = [&] {
            x::telem::Frame fr;
            fr.emplace(ch.key, x::telem::Series(texts));
            fr.emplace_time(0, x::telem::Series(stamps));
            ASSERT_NIL(writer.write(fr));
            texts.clear();
            stamps.clear();
            size = 0;
        };
        for (const auto length: lengths) {
            if (size > 0 && size + length > 1'000'000) flush();
            times.push_back(start + x::telem::MILLISECOND * times.size());
            stamps.push_back(times.back());
            texts.emplace_back(length, 'a');
            size += length;
        }
        flush();
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
        all.emplace(
            ch.key,
            x::telem::TimeRange{start, times.back() + x::telem::TimeSpan(1)}
        );
        types.emplace(ch.key, ch.data_type);
    };
    store(std::vector<std::size_t>(2'500, 10));
    std::vector<std::size_t> lengths(700, 10);
    lengths.insert(lengths.end(), 60, 200'000);
    lengths.push_back(3'500'000);
    lengths.insert(lengths.end(), 20, 10);
    store(lengths);
    store({3'500'000, 10});
    store({3'500'000, 10});
    ASSERT_TRUE(ASSERT_NIL_P(read_times(this->client->telem, all, types)) == stored);
}

/// @brief read_times should return the error of a read that the Core refuses.
TEST_F(DrainerTest, ReadTimesReturnsTheErrorOfARefusedRead) {
    const auto now = x::telem::Timestamp::now();
    // The Core has no channel with the key 1000.
    ASSERT_OCCURRED_AS_P(
        read_times(
            this->client->telem,
            {{1000, {now, now + x::telem::SECOND}}},
            {{1000, x::telem::FLOAT32_T}}
        ),
        x::errors::NOT_FOUND
    );
}

/// @brief it should store a segment in the Core and remove it, so the same frames
/// later reach the frames that the Core stores and lose nothing.
TEST_F(DrainerTest, DrainsASegmentToTheCore) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const std::vector times{
        start,
        start + x::telem::SECOND,
        start + 2 * x::telem::SECOND
    };
    this->write_segment(times);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    this->write_segment(times);
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should store a segment in the data type it was spooled in after a channel
/// edit changes the type of its channel.
TEST_F(DrainerTest, DrainsASegmentSpooledBeforeADataTypeChange) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    this->write_segment({start, start + x::telem::SECOND});
    const x::json::json set = {
        {"type", "set"},
        {"set",
         {{"path", {"data_type"}},
          {"value", x::telem::FLOAT64_T.name()},
          {"guards", x::json::json::array()}}},
    };
    ASSERT_NIL_P(post_api(
        "/channel/dispatch",
        {{"key", this->data.key}, {"actions", x::json::json::array({set})}}
    ));
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    auto iter = ASSERT_NIL_P(this->client->telem.open_iterator(
        synnax::framer::IteratorConfig{
            .channels = {this->data.key},
            .bounds = x::telem::TimeRange(start, start + 2 * x::telem::SECOND),
        }
    ));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next(2 * x::telem::SECOND)));
    ASSERT_EQ(iter.value.size(), 1);
    const auto &got = iter.value.series->at(0);
    ASSERT_EQ(got.data_type(), x::telem::FLOAT32_T);
    ASSERT_EQ(got.values<float>(), (std::vector{1.5f, 1.5f}));
    ASSERT_NIL(iter.close());
}

/// @brief it should store a segment in a unit that its channel never had.
TEST_F(DrainerTest, DrainsASegmentInANewUnit) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto header = this->header(this->cluster);
    header.unit_keys = {x::unit::NAMED_KEY};
    header.unit_texts = {{this->data.key, "bar"}};
    this->write_segment({start}, header);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    const auto ch = ASSERT_NIL_P(this->client->channels.retrieve(this->data.key));
    const auto &units = ch.units.value();
    const auto bar = std::ranges::find_if(units, [](const auto &unit) {
        return unit.second == "bar";
    });
    ASSERT_NE(bar, units.end());
    auto iter = ASSERT_NIL_P(this->client->telem.open_iterator(
        synnax::framer::IteratorConfig{
            .channels = {this->data.key},
            .bounds = x::telem::TimeRange(start, start + x::telem::SECOND),
        }
    ));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next(x::telem::SECOND)));
    ASSERT_EQ(iter.value.size(), 1);
    EXPECT_EQ(iter.value.series->at(0).unit_key, bar->first);
    ASSERT_NIL(iter.close());
}

/// @brief it should store a segment in the unit it was spooled in after a channel edit
/// changes the unit of its channel.
TEST_F(DrainerTest, DrainsASegmentSpooledBeforeAUnitChange) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto header = this->header(this->cluster);
    header.unit_keys = {0};
    this->write_segment({start}, header);
    const x::json::json set = {
        {"type", "set_unit"},
        {"set_unit", {{"unit", "psi"}}},
    };
    ASSERT_NIL_P(post_api(
        "/channel/dispatch",
        {{"key", this->data.key}, {"actions", x::json::json::array({set})}}
    ));
    const auto in_psi = ASSERT_NIL_P(this->client->channels.retrieve(this->data.key));
    header.unit_keys = {in_psi.unit_key};
    this->write_segment({start + x::telem::SECOND}, header);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    auto iter = ASSERT_NIL_P(this->client->telem.open_iterator(
        synnax::framer::IteratorConfig{
            .channels = {this->data.key},
            .bounds = x::telem::TimeRange(start, start + 2 * x::telem::SECOND),
        }
    ));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next(2 * x::telem::SECOND)));
    ASSERT_EQ(iter.value.size(), 2);
    EXPECT_EQ(iter.value.series->at(0).unit_key, 0);
    EXPECT_EQ(iter.value.series->at(1).unit_key, in_psi.unit_key);
    ASSERT_NIL(iter.close());
}

/// @brief it should skip the frames of a commit that the Core stores, and store the
/// rest.
TEST_F(DrainerTest, SkipsOnlyTheFramesThatTheCoreStores) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto drainer = this->drainer();
    this->write_segment({start, start + x::telem::SECOND});
    ASSERT_TRUE(this->drained(drainer.get()));
    this->write_segment(
        {start, start + x::telem::SECOND, start + 10 * x::telem::SECOND}
    );
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    const x::telem::TimeRange bounds{start, start + 20 * x::telem::SECOND};
    ASSERT_EQ(this->stored(this->data, bounds).size(), 3);
    this->write_segment({start + 10 * x::telem::SECOND});
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should skip the frames that the Core stores, as when an outage hid the
/// commits of a live writer, and send the frames after them through one writer.
TEST_F(DrainerTest, SendsTheFramesAfterTheStoredFramesThroughOneWriter) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    std::vector<x::telem::Timestamp> times;
    times.reserve(100);
    for (int i = 0; i < 100; i++)
        times.push_back(start + i * x::telem::MILLISECOND);
    this->store(std::vector(times.begin(), times.begin() + 50));
    this->write_segment(times);
    const auto syncs = std::make_shared<std::atomic<std::size_t>>(0);
    this->count_syncs(syncs);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    const x::telem::TimeRange bounds{start, start + x::telem::SECOND};
    ASSERT_EQ(this->stored(this->data, bounds).size(), times.size());
    // A frame sent through its own writer commits its own read offset, so one
    // frame at a time syncs the offset file once per frame.
    ASSERT_LE(syncs->load(), 5);
}

/// @brief it should send alone only the frame whose writer the Core refuses to open,
/// and send the frames after it through one writer.
TEST_F(DrainerTest, SendsTheFramesAfterARefusedFrameThroughOneWriter) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    std::vector<x::telem::Timestamp> times;
    times.reserve(50);
    for (int i = 0; i < 50; i++)
        times.push_back(start + i * (10 * x::telem::MILLISECOND));
    this->store_around(start);
    this->write_segment(times);
    const auto syncs = std::make_shared<std::atomic<std::size_t>>(0);
    this->count_syncs(syncs);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 1);
    const x::telem::TimeRange bounds{
        start - x::telem::SECOND,
        start + x::telem::SECOND
    };
    // The two samples around start, and every frame but the first.
    ASSERT_EQ(this->stored(this->data, bounds).size(), times.size() + 1);
    ASSERT_LE(syncs->load(), 5);
}

/// @brief it should drain the next segments after a remove that deleted a segment file
/// and then failed.
TEST_F(DrainerTest, DrainsPastASegmentWhoseRemoveFailed) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    this->write_segment({start});
    this->write_segment({start + x::telem::SECOND});
    auto failed = std::make_shared<std::atomic<bool>>(false);
    this->reopen({
        .disk = {
            .remove = [failed](const std::filesystem::path &path) {
                if (const auto err = x::fs::remove(path)) return err;
                if (path.extension() != ".seg" || failed->exchange(true))
                    return x::errors::NIL;
                return x::errors::Error(x::fs::FS_ERROR, "failed to sync directory");
            },
        },
    });
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_TRUE(failed->load());
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should delete and count a segment of another cluster.
TEST_F(DrainerTest, DeletesASegmentOfAnotherCluster) {
    this->write_segment({x::telem::Timestamp::now()}, x::uuid::create());
    ASSERT_EQ(this->reported_losses(), (Losses{.segments = 1}));
}

/// @brief it should count a segment of another cluster whose file a failed remove
/// deleted.
TEST_F(DrainerTest, CountsASegmentOfAnotherClusterWhoseRemoveFailed) {
    this->write_segment({x::telem::Timestamp::now()}, x::uuid::create());
    this->reopen({
        .disk = {
            .remove = [](const std::filesystem::path &path) {
                if (const auto err = x::fs::remove(path)) return err;
                if (path.extension() != ".seg") return x::errors::NIL;
                return x::errors::Error(x::fs::FS_ERROR, "failed to sync directory");
            },
        },
    });
    ASSERT_EQ(this->reported_losses(), (Losses{.segments = 1}));
}

/// @brief it should set aside a segment with no cluster.
TEST_F(DrainerTest, SetsAsideASegmentWithNoCluster) {
    this->write_segment({x::telem::Timestamp::now()}, x::uuid::UUID());
    const auto drainer = this->drainer();
    ASSERT_EVENTUALLY_EQ(this->spool->bad_segments().size(), 1);
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().segments, 0);
}

/// @brief it should leave the channels to a live writer of any authority, and send
/// the segment once that writer closes.
TEST_F(DrainerTest, WaitsForALiveWriterThatHoldsTheChannels) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto holder = ASSERT_NIL_P(this->client->telem.open_writer({
        .channels = {this->data.key},
        .start = start,
        .authorities = {1},
        .subject = {.name = "holder"},
    }));
    const std::vector times{start, start + x::telem::SECOND};
    this->write_segment(times);
    const auto drainer = this->drainer();
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    ASSERT_EQ(this->spool->segments().size(), 1);
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_NIL(holder.close());
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_EQ(
        this->stored(this->data, {start, start + 2 * x::telem::SECOND}),
        std::vector<float>(times.size(), 1.5f)
    );
}

/// @brief it should drain the segments of the last run of a task, in another unit and
/// another data type, while the writer of its new run is open. That writer opens with
/// no start, so it holds only the time from its first frame on.
TEST_F(DrainerTest, DrainsSegmentsInAnotherFormatBesideTheLiveWriterOfTheirTask) {
    const auto now = x::telem::Timestamp::now();
    const auto start = now - x::telem::HOUR;
    auto header = this->header(this->cluster);
    header.unit_keys = {0};
    this->write_segment({start, start + x::telem::SECOND}, header);
    header.data_types = {x::telem::FLOAT64_T};
    {
        x::telem::Frame fr;
        fr.emplace(this->data.key, x::telem::Series(4.5));
        fr.emplace_time(0, x::telem::Series(std::vector{start + x::telem::MINUTE}));
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        ASSERT_NIL(writer->write(fr));
        ASSERT_NIL(writer->close());
    }
    const x::json::json set = {
        {"type", "set_unit"},
        {"set_unit", {{"unit", "psi"}}},
    };
    ASSERT_NIL_P(post_api(
        "/channel/dispatch",
        {{"key", this->data.key}, {"actions", x::json::json::array({set})}}
    ));
    const auto in_psi = ASSERT_NIL_P(this->client->channels.retrieve(this->data.key));
    auto live = ASSERT_NIL_P(this->client->telem.open_writer({
        .channels = {this->data.key},
        .authorities = {x::control::AUTHORITY_ABSOLUTE},
        .subject = {.name = "drainer_test"},
        .time_groups = {{this->data.key}},
        .data_types = {{this->data.key, x::telem::FLOAT32_T}},
        .units = {{this->data.key, {.key = in_psi.unit_key, .text = "psi"}}},
    }));
    ASSERT_NIL(live.write(frame_at(this->data, now, 2.5f)));
    ASSERT_NIL_P(live.commit());
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    // No mark is left that a replay of the task would wait for.
    ASSERT_TRUE(this->spool->order().empty());
    ASSERT_NIL(live.write(frame_at(this->data, now + x::telem::SECOND, 3.5f)));
    ASSERT_NIL_P(live.commit());
    ASSERT_NIL(live.close());
    const auto before = start + x::telem::SECOND * 2;
    EXPECT_EQ(this->stored(this->data, {start, before}), (std::vector{1.5f, 1.5f}));
    const x::telem::TimeRange after{now, now + x::telem::MINUTE};
    EXPECT_EQ(this->stored(this->data, after), (std::vector{2.5f, 3.5f}));
    const auto half = start + x::telem::HOUR / 2;
    EXPECT_EQ(this->stored<double>(this->data, {before, half}), std::vector{4.5});
}

/// @brief it should drain the segments of other channels while a live writer holds
/// the channels of an earlier segment.
TEST_F(DrainerTest, DrainsPastASegmentThatALiveWriterHolds) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto holder = ASSERT_NIL_P(this->client->telem.open_writer({
        .channels = {this->data.key},
        .start = start,
        .authorities = {x::control::AUTHORITY_ABSOLUTE},
        .subject = {.name = "holder"},
    }));
    this->write_segment({start});
    const auto other = create_stored_channel(*this->client);
    this->write_spooled(
        this->timed_header({{other.key}}),
        {{frame_at(other, start, 1.5f), {}}}
    );
    const auto held = this->spool->segments().front();
    const auto drainer = this->drainer();
    ASSERT_EVENTUALLY_EQ(this->spool->segments().size(), 1);
    ASSERT_EQ(this->spool->segments().front(), held);
    ASSERT_NIL(holder.close());
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should write the frames of two segments that pass a channel back and
/// forth in time order, also after a restart, so the Core stores all of them.
TEST_F(DrainerTest, DrainsInterleavedSegmentsInTimeOrderAfterARestart) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    auto giver = this->header(this->cluster);
    giver.task = x::uuid::create();
    auto taker = this->header(this->cluster);
    taker.task = x::uuid::create();
    this->write_segment({at(0), at(1), at(4), at(5)}, giver);
    this->write_segment({at(2), at(3)}, taker);
    this->reopen();
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_EQ(this->stored(this->data, {at(0), at(6)}), std::vector<float>(6, 1.5f));
}

/// @brief it should hold back a segment at the next frame of a segment that a live
/// writer holds and that shares a channel with it, and move its marks to that frame.
TEST_F(DrainerTest, HoldsBackASegmentBehindAHeldSegmentThatSharesAChannel) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    const auto first_only = create_stored_channel(*this->client);
    const auto second_only = create_stored_channel(*this->client);
    const auto write = [&](const synnax::channel::Channel &own,
                           const std::vector<x::telem::Timestamp> &times) {
        const auto writer = ASSERT_NIL_P(
            this->spool->open_writer(this->timed_header({{this->data.key, own.key}}))
        );
        for (const auto &t: times) {
            auto fr = frame_at(this->data, t, 1.5f);
            fr.emplace(own.key, x::telem::Series(2.5f));
            ASSERT_NIL(writer->write(fr));
        }
        ASSERT_NIL(writer->close());
    };
    write(first_only, {at(0), at(1), at(4), at(5)});
    write(second_only, {at(2), at(3)});
    auto holder = ASSERT_NIL_P(this->client->telem.open_writer({
        .channels = {second_only.key},
        .start = at(2),
        .authorities = {1},
        .subject = {.name = "holder"},
    }));
    const auto drainer = this->drainer();
    const auto other = this->spool->order().owner();
    // The first segment sends t0 and t1, then waits at t4 for the second at t2.
    ASSERT_EVENTUALLY_FALSE(
        this->spool->order().blocked(other, {first_only.key}, at(3))
    );
    ASSERT_TRUE(this->spool->order().blocked(other, {first_only.key}, at(5)));
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    ASSERT_EQ(this->spool->segments().size(), 2);
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_NIL(holder.close());
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_EQ(this->stored(this->data, {at(0), at(6)}), std::vector<float>(6, 1.5f));
}

/// @brief it should hold back the newer frames of a stopped task until a forwarder
/// that waits for its turn sends its older frames of the same channels.
TEST_F(DrainerTest, WaitsForAnEarlierForwarderOnASharedChannel) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    this->write_segment({at(2), at(3), at(4), at(5)});
    auto &order = this->spool->order();
    const auto forwarder = order.owner();
    order.mark_segment(1000, forwarder, this->data.key, at(0));
    order.set_waiting(forwarder, at(0));
    std::atomic<int> peeks = 0;
    auto cfg = this->config();
    cfg.on_peek = [&](std::uint64_t) { ++peeks; };
    Drainer drainer(std::move(cfg));
    // Two passes saw the segment and held it back.
    ASSERT_EVENTUALLY_GE(peeks.load(), 2);
    ASSERT_EQ(this->spool->segments().size(), 1);
    ASSERT_FALSE(order.blocked(forwarder, {this->data.key}, at(0)));
    auto writer = ASSERT_NIL_P(this->client->telem.open_writer({
        .channels = {this->data.key},
        .start = at(0),
        .subject = {.name = "forwarder"},
        .enable_auto_commit = false,
        .time_groups = {{this->data.key}},
    }));
    for (const auto t: {at(0), at(1)})
        ASSERT_NIL(writer.write(frame_at(this->data, t, 1.5f)));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    order.set_done(forwarder);
    order.remove_segment(1000);
    ASSERT_TRUE(this->drained());
    ASSERT_EQ(drainer.lost().frames, 0);
}

/// @brief it should save the read offset after the last frame that it delivered, so a
/// restart sends none of them again.
TEST_F(DrainerTest, SavesTheReadOffsetAfterTheLastDeliveredFrame) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    this->write_segment({at(1), at(2), at(3), at(6)});
    const auto key = this->spool->segments().at(0);
    // A forwarder with older frames stops the drain before the last frame.
    auto &order = this->spool->order();
    const auto forwarder = order.owner();
    order.mark_segment(1000, forwarder, this->data.key, at(5));
    order.set_waiting(forwarder, at(5));
    const auto drainer = this->drainer();
    ASSERT_EVENTUALLY_EQ(this->stored(this->data, {at(0), at(5)}).size(), 3);
    ASSERT_EVENTUALLY_TRUE(
        std::filesystem::exists(this->dir / (std::to_string(key) + ".offset"))
    );
    const auto reader = ASSERT_NIL_P(this->spool->open_reader(key));
    const auto next = ASSERT_NIL_P(reader->read());
    ASSERT_TRUE(next.has_value());
    ASSERT_EQ(first_timestamp(next.value()), at(6));
    order.set_done(forwarder);
    order.remove_segment(1000);
    ASSERT_TRUE(this->drained(drainer.get()));
}

/// @brief it should wait for a forwarder whose earliest mark comes first while its
/// later mark on another channel crosses the segment of the drainer, and then drain.
TEST_F(DrainerTest, FinishesWithAForwarderWhoseMarksCrossASegment) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    const auto other = create_stored_channel(*this->client);
    const auto header = this->timed_header({{this->data.key, other.key}});
    std::vector<Spooled> frames;
    for (const auto t: {at(2), at(3)}) {
        auto fr = frame_at(this->data, t, 1.5f);
        fr.emplace(other.key, x::telem::Series(2.5f));
        frames.emplace_back(std::move(fr), std::vector<std::uint32_t>{});
    }
    this->write_spooled(header, frames);
    const auto key = this->spool->segments().at(0);
    auto &order = this->spool->order();
    order.mark_segment(key, Order::DRAINER, other.key, at(2));
    order.mark_segment(key, Order::DRAINER, this->data.key, at(2));
    const auto forwarder = order.owner();
    order.mark_segment(1000, forwarder, other.key, at(1));
    order.mark_segment(1001, forwarder, this->data.key, at(4));
    std::atomic<int> peeks = 0;
    auto cfg = this->config();
    cfg.on_peek = [&](std::uint64_t) { ++peeks; };
    Drainer drainer(std::move(cfg));
    ASSERT_EVENTUALLY_GE(peeks.load(), 2);
    ASSERT_EQ(this->spool->segments().size(), 1);
    // The forwarder goes first, and the drainer finishes once it has sent.
    ASSERT_FALSE(order.blocked(forwarder, {other.key}, at(1)));
    order.remove_segment(1000);
    order.remove_segment(1001);
    ASSERT_TRUE(this->drained());
    ASSERT_EQ(drainer.lost().frames, 0);
}

/// @brief it should start on the older outage segment of a task run before its spill
/// segment, which has a smaller key but newer frames, so a task that claims during the
/// drain gets only frames newer than what the drainer sends.
TEST_F(DrainerTest, LeavesATaskOnlyTheNewerSegmentsOfItsRunAfterARestart) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    auto run = this->header(this->cluster);
    run.task = x::uuid::create();
    // A spill opens its segment before the outage segment of the same run.
    this->write_segment({at(4), at(5)}, run);
    this->write_segment({at(0), at(1)}, run);
    auto done = std::make_shared<std::promise<std::vector<std::uint64_t>>>();
    auto claimed_future = done->get_future();
    auto once = std::make_shared<std::atomic<bool>>(false);
    this->reopen({
        .on_create =
            [this, done, once, task = run.task](const std::filesystem::path &path) {
                if (path.extension() == ".offset" && !once->exchange(true))
                    done->set_value(this->spool->claim([&](const Header &h) {
                        return h.task == task;
                    }));
                return x::errors::NIL;
            },
    });
    const auto drainer = this->drainer();
    ASSERT_EQ(
        claimed_future.wait_for(std::chrono::seconds(10)),
        std::future_status::ready
    );
    const auto claimed = claimed_future.get();
    ASSERT_FALSE(claimed.empty());
    // The task replays what it claimed, then writes a live frame.
    std::vector<x::telem::Frame> frames;
    for (const auto key: claimed) {
        const auto reader = ASSERT_NIL_P(this->spool->open_reader(key));
        while (true) {
            auto fr = ASSERT_NIL_P(reader->read());
            if (!fr.has_value()) break;
            frames.push_back(std::move(*fr));
        }
    }
    frames.push_back(frame_at(this->data, at(6), 1.5f));
    const auto time = [](const x::telem::Frame &fr) {
        return first_timestamp(fr).value_or(x::telem::Timestamp(0));
    };
    std::ranges::sort(frames, [&](const auto &a, const auto &b) {
        return time(a) < time(b);
    });
    auto writer = ASSERT_NIL_P(this->client->telem.open_writer(
        timed_writer_config({this->data.key}, time(frames.front()), "task")
    ));
    for (const auto &fr: frames)
        ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    for (const auto key: claimed)
        ASSERT_NIL(this->spool->remove(key));
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should let a task claim every segment of its run while the drainer reads
/// the first frame of one of them to order them.
TEST_F(DrainerTest, LetsATaskClaimASegmentWhoseFirstFrameItReads) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    auto run = this->header(this->cluster);
    run.task = x::uuid::create();
    this->write_segment({at(4), at(5)}, run);
    this->write_segment({at(0), at(1)}, run);
    const auto keys = this->spool->segments();
    std::vector<std::uint64_t> claimed;
    std::atomic<bool> peeked = false;
    std::atomic<bool> done = false;
    auto cfg = this->config();
    cfg.on_peek = [&](const std::uint64_t key) {
        if (key != keys.front() || peeked.exchange(true)) return;
        claimed = this->spool->claim([&](const Header &h) {
            return h.task == run.task;
        });
        done = true;
    };
    Drainer drainer(std::move(cfg));
    ASSERT_EVENTUALLY_TRUE(done.load());
    ASSERT_EQ(claimed, keys);
    ASSERT_TRUE(this->spool->segments().empty());
    for (const auto key: claimed)
        ASSERT_NIL(this->spool->remove(key));
    ASSERT_EQ(drainer.lost().frames, 0);
}

/// @brief it should leave a segment that a task claims after the drainer lists it, and
/// drain the next segment in the same pass.
TEST_F(DrainerTest, LeavesASegmentThatATaskClaims) {
    auto [keys, claimed] = this->claim_during_drain();
    const auto drainer = this->drainer(x::telem::HOUR);
    ASSERT_EQ(claimed.get(), std::vector{keys.at(1)});
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    const auto reader = ASSERT_NIL_P(this->spool->open_reader(keys.at(1)));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
}

/// @brief it should skip a segment that a task claims and removes after the drainer
/// lists it, and drain the next segment in the same pass.
TEST_F(DrainerTest, SkipsASegmentThatATaskRemoves) {
    auto [keys, claimed] = this->claim_during_drain();
    const auto drainer = this->drainer(x::telem::HOUR);
    ASSERT_EQ(claimed.get(), std::vector{keys.at(1)});
    ASSERT_NIL(this->spool->remove(keys.at(1)));
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_OCCURRED_AS_P(this->spool->open_reader(keys.at(1)), NOT_FOUND);
}

/// @brief it should store the samples of the channels that the Core still has when it
/// deleted another channel of the segment, and report the samples of that channel.
TEST_F(DrainerTest, DrainsTheChannelsThatTheCoreStillHas) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const std::vector times{start, start + x::telem::SECOND};
    auto reported = std::make_shared<std::atomic<std::uint64_t>>(0);
    auto cfg = this->config();
    cfg.on_loss = [reported](const Losses &lost, const std::vector<BadSegment> &) {
        reported->store(lost.deleted_samples);
    };
    this->write_deleted_segment(times);
    Drainer drainer(std::move(cfg));
    ASSERT_TRUE(this->drained(&drainer));
    ASSERT_EVENTUALLY_EQ(reported->load(), 2 * times.size());
    ASSERT_EQ(this->stored(this->data, {start, start + x::telem::HOUR}).size(), 2);
    // Each frame that the Core stores counts as delivered when it comes again, with
    // the samples of the deleted channel that it holds.
    this->write_deleted_segment(times);
    ASSERT_TRUE(this->drained(&drainer));
    ASSERT_EQ(drainer.lost(), (Losses{.deleted_samples = 4 * times.size()}));
}

/// @brief it should count the deleted samples of a refused commit once, as it sends
/// its frames again in smaller groups, and not count them for the frame that the Core
/// refuses.
TEST_F(DrainerTest, CountsTheDeletedSamplesOfARefusedCommitOnce) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    this->store_around(start + x::telem::SECOND);
    this->write_deleted_segment(
        {start, start + x::telem::SECOND, start + 2 * x::telem::SECOND}
    );
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 1);
    ASSERT_EQ(drainer->lost().deleted_samples, 4);
}

/// @brief it should count the deleted samples of each frame once when a Core outage
/// cuts the drain and it sends the frames again.
TEST_F(DrainerTest, CountsTheDeletedSamplesOnceAfterAnOutage) {
    CorePipe pipe(test_client_config().port);
    const auto times = outage_times();
    this->write_deleted_segment(times);
    const auto drainer = this->drainer_through(pipe);
    this->cut_during_drain(pipe);
    // A frame whose commit the cut hid comes again, and the Core stores it, so its
    // deleted samples count once. A frame that the Core refuses counts only in frames.
    const auto lost = drainer->lost();
    ASSERT_LE(lost.frames, 1);
    ASSERT_EQ(lost.deleted_samples, 2 * (times.size() - lost.frames));
}

/// @brief it should not count the deleted samples of frames whose read offset it
/// failed to commit, since it sends those frames again.
TEST_F(DrainerTest, CountsNoDeletedSamplesBeforeTheirReadOffsetMoves) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const std::vector times{start, start + x::telem::SECOND};
    this->write_deleted_segment(times);
    const auto failed = this->fail_first_commit(this->spool->segments().at(0));
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_TRUE(failed->load());
    // The Core stored the frames before the failure, so they count as delivered once
    // when they come again.
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_EQ(drainer->lost().deleted_samples, 2 * times.size());
}

/// @brief it should count a refused frame once when it fails to commit the read offset
/// after the frame, since the Core refuses the frame again.
TEST_F(DrainerTest, CountsARefusedFrameOnceWhenItsReadOffsetFails) {
    this->write_refused_segment({x::telem::Timestamp::now() - x::telem::HOUR}, {0});
    const auto failed = this->fail_first_commit(this->spool->segments().at(0));
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_TRUE(failed->load());
    ASSERT_EQ(drainer->lost(), (Losses{.frames = 1}));
}

/// @brief it should close its writer and open one on the channels that the
/// authority filter kept when the dropped channels of a frame change.
TEST_F(DrainerTest, OpensOnTheKeptChannelsWhenTheDroppedChannelsChange) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto other = create_stored_channel(*this->client);
    const auto header = this->timed_header({{this->data.key, other.key}});
    std::vector<Spooled> frames;
    for (int i = 0; i < 6; i++) {
        const auto t = start + i * x::telem::SECOND;
        const bool partial = i == 2 || i == 3;
        auto fr = frame_at(other, t, static_cast<float>(10 + i));
        if (!partial)
            fr.emplace(this->data.key, x::telem::Series(static_cast<float>(i)));
        frames.emplace_back(
            std::move(fr),
            partial ? std::vector{this->data.key} : std::vector<std::uint32_t>{}
        );
    }
    this->write_spooled(header, frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + 10 * x::telem::SECOND};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0, 1, 4, 5}));
    ASSERT_EQ(
        this->stored(other, bounds),
        (std::vector<float>{10, 11, 12, 13, 14, 15})
    );
}

/// @brief it should send the frames before a change of the dropped channels when the
/// next frame waits for an earlier forwarder, and go on with the new channels after.
TEST_F(DrainerTest, SendsTheFramesBeforeAChangeThatWaitsForAForwarder) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    const auto other = create_stored_channel(*this->client);
    const auto header = this->timed_header({{this->data.key, other.key}});
    auto both = frame_at(this->data, at(0), 0);
    both.emplace(other.key, x::telem::Series(10.0f));
    this->write_spooled(
        header,
        {{std::move(both), {}}, {frame_at(other, at(2), 12), {this->data.key}}}
    );
    auto &order = this->spool->order();
    const auto forwarder = order.owner();
    order.mark_segment(1000, forwarder, other.key, at(1));
    order.set_waiting(forwarder, at(1));
    const auto drainer = this->drainer();
    const x::telem::TimeRange bounds{s, at(10)};
    ASSERT_EVENTUALLY_EQ(this->stored(this->data, bounds).size(), 1);
    ASSERT_EQ(this->spool->segments().size(), 1);
    this->store_timed({other.key}, {at(1)}, 11);
    order.set_done(forwarder);
    order.remove_segment(1000);
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0}));
    ASSERT_EQ(this->stored(other, bounds), (std::vector<float>{10, 11, 12}));
}

/// @brief it should lose only the frames that the Core refuses of a group, and send
/// the others with few writers and commits.
TEST_F(DrainerTest, SendsTheFramesAroundARefusedFrameInGroups) {
    const auto times = outage_times();
    const std::set<std::size_t> bad{20};
    this->write_refused_segment(times, bad);
    const auto syncs = std::make_shared<std::atomic<std::size_t>>(0);
    this->count_syncs(syncs);
    const CorePipe pipe(test_client_config().port);
    const auto drainer = this->drainer_through(pipe, DEFAULT_COMMIT_BYTES);
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), (Losses{.frames = 1}));
    ASSERT_EQ(
        this->stored(this->data, {times.front(), times.back() + x::telem::SECOND}),
        kept_values(times.size(), bad)
    );
    // A writer for each frame would take 50 commits and 100 calls, as each open also
    // reads the channels. The calls include the login and the checks of the client.
    ASSERT_LE(pipe.calls(), 45);
    ASSERT_LE(syncs->load(), 15);
}

/// @brief it should send no more than a few writers past one for each frame when the
/// Core refuses every frame.
TEST_F(DrainerTest, SendsFewExtraWritersWhenTheCoreRefusesEachFrame) {
    const auto times = outage_times();
    std::set<std::size_t> bad;
    for (std::size_t i = 0; i < times.size(); i++)
        bad.insert(i);
    this->write_refused_segment(times, bad);
    const CorePipe pipe(test_client_config().port);
    const auto drainer = this->drainer_through(pipe, DEFAULT_COMMIT_BYTES);
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), (Losses{.frames = times.size()}));
    // Each open takes two calls.
    ASSERT_LE(pipe.calls(), 2 * (times.size() + 15));
}

/// @brief it should lose only the refused frames when the Core refuses several of a
/// group, next to each other and at both ends.
TEST_F(DrainerTest, KeepsTheFramesBetweenRefusedFrames) {
    const auto times = outage_times();
    const std::set<std::size_t> bad{0, 7, 8, 9, 31, 33, 49};
    this->write_refused_segment(times, bad);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), (Losses{.frames = bad.size()}));
    ASSERT_EQ(
        this->stored(this->data, {times.front(), times.back() + x::telem::SECOND}),
        kept_values(times.size(), bad)
    );
}

/// @brief it should drop and count only a frame whose text is too long for the Core to
/// receive, and send the frames around it.
TEST_F(DrainerTest, DropsAFrameThatIsTooLongForTheCore) {
    const auto text = create_stored_channel(*this->client, x::telem::STRING_T);
    auto header = this->header(this->cluster);
    header.channels = {text.key};
    header.data_types = {x::telem::STRING_T};
    header.time_groups = {{text.key}};
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
    // clang-tidy refuses a constructor with this length.
    std::string too_long;
    too_long.resize(TOO_LONG_TEXT, 'a');
    for (int i = 0; i < 5; i++) {
        x::telem::Frame fr;
        fr.emplace(text.key, x::telem::Series(i == 2 ? too_long : std::to_string(i)));
        fr.emplace_time(0, x::telem::Series(start + i * x::telem::MILLISECOND));
        ASSERT_NIL(writer->write(fr));
    }
    ASSERT_NIL(writer->close());
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), (Losses{.frames = 1}));
    ASSERT_EQ(
        this->stored<std::string>(text, {start, start + x::telem::SECOND}),
        (std::vector<std::string>{"0", "1", "3", "4"})
    );
}

/// @brief it should set aside a segment that fails its checks.
TEST_F(DrainerTest, SetsAsideABadSegment) {
    this->write_segment({x::telem::Timestamp::now() - x::telem::HOUR});
    this->damage_last_frame();
    auto reported = std::make_shared<std::atomic<std::size_t>>(0);
    auto cfg = this->config();
    cfg.on_loss = [reported](const Losses &, const std::vector<BadSegment> &bad) {
        reported->store(bad.size());
    };
    const Drainer drainer(std::move(cfg));
    ASSERT_EVENTUALLY_EQ(reported->load(), 1);
    ASSERT_EQ(this->spool->bad_segments().size(), 1);
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should report a damaged tail that it finds in a segment that a failed
/// writer left without a close record.
TEST_F(DrainerTest, ReportsADamagedTailItFindsWhileItRuns) {
    const auto failing = std::make_shared<std::atomic<bool>>(false);
    this->reopen({
        .on_sync = [failing](const x::errors::Error &err) {
            if (failing->load()) return x::errors::Error("test.disk", "disk failed");
            return err;
        },
    });
    {
        const auto writer = ASSERT_NIL_P(
            this->spool->open_writer(this->header(this->cluster))
        );
        ASSERT_NIL(
            writer->write(frame_at(this->data, x::telem::Timestamp::now(), 1.5f))
        );
        *failing = true;
        ASSERT_TRUE(static_cast<bool>(writer->close()));
        *failing = false;
    }
    const auto key = this->spool->segments().at(0);
    {
        std::ofstream file(
            this->dir / (std::to_string(key) + ".seg"),
            std::ios::binary | std::ios::app
        );
        file.write("\x40\x00\x00", 3);
    }
    auto reported = std::make_shared<std::atomic<bool>>(false);
    auto cfg = this->config();
    cfg.on_loss = [reported](const Losses &, const std::vector<BadSegment> &) {
        reported->store(true);
    };
    const Drainer drainer(std::move(cfg));
    ASSERT_TRUE(this->drained());
    ASSERT_EQ(this->spool->cut(), 3);
    ASSERT_EVENTUALLY_TRUE(reported->load());
}

/// @brief it should count only the frame with no timestamp, and send the frames after
/// it through one writer.
TEST_F(DrainerTest, SendsTheFramesAfterAFrameWithNoTimestampInOneGroup) {
    const auto times = outage_times();
    {
        const auto writer = ASSERT_NIL_P(
            this->spool->open_writer(this->header(this->cluster))
        );
        x::telem::Frame fr;
        fr.emplace(this->data.key, x::telem::Series(1.5f));
        ASSERT_NIL(writer->write(fr));
        for (const auto &t: times)
            ASSERT_NIL(writer->write(frame_at(this->data, t, 1.5f)));
        ASSERT_NIL(writer->close());
    }
    const auto syncs = std::make_shared<std::atomic<std::size_t>>(0);
    this->count_syncs(syncs);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), (Losses{.frames = 1}));
    ASSERT_EQ(
        this->stored(this->data, {times.front(), times.back() + x::telem::SECOND})
            .size(),
        times.size()
    );
    ASSERT_LE(syncs->load(), 5);
}

/// @brief it should deliver the good frames of a segment before it sets aside the
/// damage after them.
TEST_F(DrainerTest, DeliversTheFramesBeforeTheDamage) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const std::vector times{
        start,
        start + x::telem::SECOND,
        start + 2 * x::telem::SECOND
    };
    this->write_segment(times);
    this->damage_last_frame();
    const auto drainer = this->drainer();
    ASSERT_EVENTUALLY_EQ(this->spool->bad_segments().size(), 1);
    ASSERT_TRUE(this->spool->segments().empty());
    // The first frame reached the Core.
    const x::telem::TimeRange first{start, start + x::telem::TimeSpan(1)};
    ASSERT_EQ(this->stored(this->data, first), (std::vector{1.5f}));
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should count an overlap of a frame that a live writer sent as delivered,
/// and any other overlap of a frame that the Core does not store as lost.
TEST_F(DrainerTest, CountsAnOverlapOfSentFramesAsDelivered) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const std::vector times{
        start,
        start + x::telem::SECOND,
        start + 2 * x::telem::SECOND
    };
    for (const auto &t: times)
        this->store_around(t);
    this->write_segment(times);
    {
        const auto reader = ASSERT_NIL_P(
            this->spool->open_reader(this->spool->segments().at(0))
        );
        for (int i = 0; i < 2; i++)
            ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        reader->mark_sent();
    }
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 1);
}

/// @brief it should count a sent frame that the Core refuses for any reason but an
/// overlap as lost.
TEST_F(DrainerTest, CountsAnotherRefusalOfSentFramesAsLost) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    {
        const auto writer = ASSERT_NIL_P(
            this->spool->open_writer(this->header(this->cluster))
        );
        for (int i = 0; i < 2; i++) {
            // The Core refuses a series longer than its time.
            x::telem::Frame fr;
            fr.emplace(this->data.key, x::telem::Series(std::vector{1.5f, 2.5f}));
            fr.emplace_time(0, x::telem::Series(start + i * x::telem::SECOND));
            ASSERT_NIL(writer->write(fr));
        }
        ASSERT_NIL(writer->close());
    }
    {
        const auto reader = ASSERT_NIL_P(
            this->spool->open_reader(this->spool->segments().at(0))
        );
        for (int i = 0; i < 2; i++)
            ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        reader->mark_sent();
    }
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 2);
}

/// @brief it should prune a deleted channel from three time groups, move the time of
/// each group that is left to its new position, and keep those positions when it
/// sends only one group of a frame after a refused commit.
TEST_F(DrainerTest, MovesTheTimesOfPrunedTimeGroupsOnce) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto other = create_stored_channel(*this->client);
    // The Core holds the first group of the second frame.
    this->store_timed({this->data.key}, {start + x::telem::SECOND}, 9);
    const auto header = this->timed_header({{this->data.key}, {DELETED}, {other.key}});
    std::vector<Spooled> frames;
    for (int i = 0; i < 3; i++) {
        const auto t = start + i * x::telem::SECOND;
        x::telem::Frame fr(3);
        fr.emplace(this->data.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace(DELETED, x::telem::Series(std::vector{2.5f, 3.5f}));
        fr.emplace(other.key, x::telem::Series(static_cast<float>(10 + i)));
        fr.emplace_time(0, x::telem::Series(t));
        fr.emplace_time(1, x::telem::Series(std::vector{t, t + x::telem::MILLISECOND}));
        fr.emplace_time(2, x::telem::Series(t + x::telem::MILLISECOND * 500));
        frames.emplace_back(std::move(fr), std::vector<std::uint32_t>{});
    }
    this->write_spooled(header, frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), (Losses{.deleted_samples = 6}));
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0, 9, 2}));
    ASSERT_EQ(this->stored(other, bounds), (std::vector<float>{10, 11, 12}));
}

/// @brief it should drain time groups behind a live writer that stored later samples of
/// one of their channels, and lose no frame.
TEST_F(DrainerTest, DrainsTimeGroupsOlderThanTheStoredSamples) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto other = create_stored_channel(*this->client);
    this->store_timed({this->data.key}, {start + 10 * x::telem::SECOND}, 9);
    std::vector<Spooled> frames;
    frames.reserve(3);
    for (int i = 0; i < 3; i++)
        frames.push_back(this->split_frame(
            other,
            start + i * x::telem::SECOND,
            static_cast<float>(i)
        ));
    this->write_spooled(this->timed_header({{this->data.key}, {other.key}}), frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0, 1, 2, 9}));
    ASSERT_EQ(this->stored(other, bounds), (std::vector<float>{10, 11, 12}));
}

/// @brief it should skip a frame when the Core stores each of its time groups, send the
/// frames around it, and send the group that the Core lacks of a frame of which it
/// stores only the other one.
TEST_F(DrainerTest, SkipsAFrameOfTimeGroupsThatTheCoreStores) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto other = create_stored_channel(*this->client);
    this->store_timed({this->data.key}, {start + x::telem::SECOND}, 9);
    this->store_timed({other.key}, {start + x::telem::MILLISECOND * 1500}, 19);
    // The Core stores the time of the first group of the last frame, not of its second.
    this->store_timed({this->data.key}, {start + 3 * x::telem::SECOND}, 39);
    std::vector<Spooled> frames;
    frames.reserve(4);
    for (int i = 0; i < 4; i++)
        frames.push_back(this->split_frame(
            other,
            start + i * x::telem::SECOND,
            static_cast<float>(i)
        ));
    this->write_spooled(this->timed_header({{this->data.key}, {other.key}}), frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0, 9, 2, 39}));
    ASSERT_EQ(this->stored(other, bounds), (std::vector<float>{10, 19, 12, 13}));
}

/// @brief it should skip a frame that the Core stores at the time of each group, send
/// the frames around it, and count as refused a frame that falls between the samples
/// that the Core stores.
TEST_F(DrainerTest, CountsAFrameBetweenTheSamplesThatTheCoreStores) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto a = create_stored_channel(*this->client);
    const auto b = create_stored_channel(*this->client);
    const auto at = [&](const int ms) { return start + ms * x::telem::MILLISECOND; };
    this->store_timed({a.key, b.key}, {at(1000), at(2000)}, 9);
    this->store_timed({a.key, b.key}, {at(4000), at(6000)}, 19);
    this->write_spooled(
        this->timed_header({{a.key}, {b.key}}),
        {
            timed_frame({{a.key}, {b.key}}, at(0), 0),
            timed_frame({{a.key}, {b.key}}, at(1000), 1),
            timed_frame({{a.key}, {b.key}}, at(2000), 2),
            timed_frame({{a.key}, {b.key}}, at(3000), 3),
            timed_frame({{a.key}, {b.key}}, at(5000), 5),
        }
    );
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), (Losses{.frames = 1}));
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    for (const auto &ch: {a, b})
        ASSERT_EQ(this->stored(ch, bounds), (std::vector<float>{0, 9, 9, 3, 19, 19}));
}

/// @brief it should store once each group of a segment that the Core lacks, and count
/// no loss, when the Core holds another group of the same frames, as after a kill
/// between the syncs of two groups.
TEST_F(DrainerTest, SendsTheGroupThatTheCoreLacksOfFramesThatItStoresInPart) {
    const auto times = outage_times();
    const auto a = create_stored_channel(*this->client);
    const auto b = create_stored_channel(*this->client);
    // The Core holds a for the first 40 frames, and b for the first 10.
    this->store_timed({a.key}, {times.begin(), times.begin() + 40}, 9);
    this->store_timed({b.key}, {times.begin(), times.begin() + 10}, 9);
    const std::vector<std::vector<std::uint32_t>> groups{{a.key}, {b.key}};
    std::vector<Spooled> frames;
    frames.reserve(times.size());
    for (const auto t: times)
        frames.push_back(timed_frame(groups, t, 1));
    this->write_spooled(this->timed_header(groups), frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{times.front(), times.front() + x::telem::HOUR};
    std::vector<float> of_a(50, 1);
    std::fill_n(of_a.begin(), 40, 9.0f);
    std::vector<float> of_b(50, 1);
    std::fill_n(of_b.begin(), 10, 9.0f);
    ASSERT_EQ(this->stored(a, bounds), of_a);
    ASSERT_EQ(this->stored(b, bounds), of_b);
}

/// @brief it should send once each frame of a group that the Core lacks when the frames
/// of the groups come apart at their own times, and the Core holds the times of the
/// other group.
TEST_F(DrainerTest, SendsAGroupThatTheCoreLacksInsideTheTimesOfAnother) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto counter = create_stored_channel(*this->client);
    const auto copy = create_stored_channel(*this->client);
    std::vector<x::telem::Timestamp> counted;
    std::vector<x::telem::Timestamp> copied;
    std::vector<Spooled> frames;
    for (int i = 0; i < 200; i++) {
        counted.push_back(start + i * (10 * x::telem::MILLISECOND));
        copied.push_back(counted.back() + 1500 * x::telem::MICROSECOND);
        x::telem::Frame count;
        count.emplace(counter.key, x::telem::Series(1.0f));
        count.emplace_time(0, x::telem::Series(counted.back()));
        frames.emplace_back(std::move(count), std::vector<std::uint32_t>{});
        if (i % 4 != 3) continue;
        x::telem::Frame read;
        read.emplace(copy.key, x::telem::Series(std::vector<float>(4, 1)));
        read.emplace_time(
            1,
            x::telem::Series(std::vector(copied.end() - 4, copied.end()))
        );
        frames.emplace_back(std::move(read), std::vector<std::uint32_t>{});
    }
    this->store_timed({counter.key}, {counted.begin(), counted.begin() + 100}, 9);
    this->store_timed({copy.key}, {copied.begin(), copied.begin() + 4}, 9);
    this->write_spooled(this->timed_header({{counter.key}, {copy.key}}), frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR / 2};
    std::vector<float> counts(200, 1);
    std::fill_n(counts.begin(), 100, 9.0f);
    std::vector<float> copies(200, 1);
    std::fill_n(copies.begin(), 4, 9.0f);
    ASSERT_EQ(this->stored(counter, bounds), counts);
    ASSERT_EQ(this->stored(copy, bounds), copies);
}

/// @brief it should count one lost frame when the Core stores one group of the frame,
/// and other data at the time of the other group.
TEST_F(DrainerTest, CountsAFrameWithAGroupInsideOtherStoredData) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto a = create_stored_channel(*this->client);
    const auto b = create_stored_channel(*this->client);
    this->store_timed({a.key}, {start}, 9);
    this->store_timed(
        {b.key},
        {start - x::telem::MILLISECOND, start + x::telem::MILLISECOND},
        9
    );
    const std::vector<std::vector<std::uint32_t>> groups{{a.key}, {b.key}};
    this->write_spooled(this->timed_header(groups), {timed_frame(groups, start, 1)});
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), (Losses{.frames = 1}));
}

namespace {
/// @brief refuses each read of stored samples until allowed is set.
struct ReadGate final : freighter::Middleware {
    std::atomic<bool> allowed = false;
    std::atomic<int> refused = 0;

    std::pair<freighter::Context, x::errors::Error>
    operator()(const freighter::Context context, freighter::Next &next) override {
        if (this->allowed || !context.target.path.contains("frame/iterate"))
            return next(context);
        ++this->refused;
        return {context, x::errors::Error("test.refused", "the read is refused")};
    }
};
}

/// @brief it should send a refused frame again when it cannot read what the Core
/// stores around it, and lose no sample that the Core lacks.
TEST_F(DrainerTest, RetriesARefusedFrameWhoseStoredTimesItCannotRead) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto a = create_stored_channel(*this->client);
    const auto b = create_stored_channel(*this->client);
    this->store_timed({a.key}, {start}, 9);
    this->write_spooled(
        this->timed_header({{a.key, b.key}}),
        {timed_frame({{a.key, b.key}}, start, 1)}
    );
    const auto gate = std::make_shared<ReadGate>();
    auto cfg = this->config();
    cfg.client = std::make_shared<synnax::Synnax>(
        test_client_config(),
        std::vector<std::shared_ptr<freighter::Middleware>>{gate}
    );
    const auto drainer = std::make_unique<Drainer>(std::move(cfg));
    ASSERT_EVENTUALLY_GE(gate->refused.load(), 3);
    ASSERT_EQ(drainer->lost(), Losses{});
    ASSERT_FALSE(this->spool->segments().empty());
    gate->allowed = true;
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(b, bounds), (std::vector<float>{1}));
}

/// @brief it should count a refused frame as lost when it has a start and no times, as
/// they cannot tell which samples the Core lacks.
TEST_F(DrainerTest, CountsARefusedFrameWithNoTimes) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    this->store({start});
    x::telem::Series values(std::vector<float>{1});
    values.time_range = {start, start + x::telem::TimeSpan(1)};
    x::telem::Frame fr;
    fr.emplace(this->data.key, std::move(values));
    this->write_spooled(this->header(this->cluster), {Spooled(std::move(fr), {})});
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), (Losses{.frames = 1}));
}

/// @brief it should send the samples of a frame that are after the stored domain that
/// holds its start, and count no loss.
TEST_F(DrainerTest, SplitsAFrameAtTheEndOfTheStoredData) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [&](const int i) { return start + i * x::telem::MILLISECOND; };
    const auto name = create_stored_channel(*this->client, x::telem::STRING_T);
    this->store({at(0), at(1)});
    auto header = this->header(this->cluster);
    header.channels.push_back(name.key);
    header.data_types.push_back(x::telem::STRING_T);
    header.time_groups = {{this->data.key, name.key}};
    x::telem::Frame fr;
    const std::vector times{at(0), at(1), at(2), at(3)};
    fr.emplace(this->data.key, x::telem::Series(std::vector<float>{0, 1, 2, 3}));
    fr.emplace(
        name.key,
        x::telem::Series(std::vector<std::string>{"a", "b", "c", "d"})
    );
    fr.emplace_time(0, x::telem::Series(times));
    this->write_spooled(header, {Spooled(std::move(fr), {})});
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{1.5, 1.5, 2, 3}));
    ASSERT_EQ(
        this->stored<std::string>(name, bounds),
        (std::vector<std::string>{"a", "b", "c", "d"})
    );
}

/// @brief it should send a channel that the Core lacks when the Core stores the time of
/// the frame on another channel of its group.
TEST_F(DrainerTest, SendsAChannelThatTheCoreLacksOfAStoredGroup) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto a = create_stored_channel(*this->client);
    const auto b = create_stored_channel(*this->client);
    this->store_timed({a.key}, {start}, 9);
    this->write_spooled(
        this->timed_header({{a.key, b.key}}),
        {timed_frame({{a.key, b.key}}, start, 1)}
    );
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(a, bounds), (std::vector<float>{9}));
    ASSERT_EQ(this->stored(b, bounds), (std::vector<float>{1}));
}

/// @brief it should skip a frame that the Core holds on each channel that the frame
/// has, and send the channel that the Core misses, for groups that the authority filter
/// dropped in whole or in part and for groups with no samples.
TEST_F(DrainerTest, ChecksOnlyTheChannelsOfAFrameWithMissingChannels) {
    struct Case {
        std::string name;
        /// @brief the time groups, by the position of each channel in channels.
        std::vector<std::vector<std::size_t>> groups;
        std::size_t gone;
        bool dropped;
    };
    const std::vector<Case> cases{
        {"first group dropped", {{2}, {0}, {1}}, 2, true},
        {"middle group dropped", {{0}, {2}, {1}}, 2, true},
        {"last group dropped", {{0}, {1}, {2}}, 2, true},
        {"group dropped in part", {{2, 0}, {1}}, 2, true},
        {"group with no samples", {{2}, {0}, {1}}, 2, false},
    };
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto drainer = this->drainer();
    for (const auto &c: cases)
        for (const bool held: {true, false}) {
            SCOPED_TRACE(c.name + (held ? ", held" : ", held in part"));
            std::vector<std::uint32_t> channels;
            channels.reserve(3);
            for (int i = 0; i < 3; i++)
                channels.push_back(create_stored_channel(*this->client).key);
            std::vector<std::vector<std::uint32_t>> groups;
            x::telem::Frame fr;
            for (std::size_t g = 0; g < c.groups.size(); g++) {
                auto &group = groups.emplace_back();
                bool present = false;
                for (const auto i: c.groups[g]) {
                    group.push_back(channels[i]);
                    if (i == c.gone) continue;
                    fr.emplace(channels[i], x::telem::Series(1.0f));
                    present = true;
                }
                if (present)
                    fr.emplace_time(
                        static_cast<std::uint32_t>(g),
                        x::telem::Series(start)
                    );
            }
            this->store_timed({channels[0]}, {start}, 9);
            if (held) this->store_timed({channels[1]}, {start}, 9);
            std::vector<std::uint32_t> dropped;
            if (c.dropped) dropped.push_back(channels[c.gone]);
            this->write_spooled(
                this->timed_header(groups),
                {Spooled(std::move(fr), dropped)}
            );
            ASSERT_TRUE(this->drained(drainer.get()));
            ASSERT_EQ(drainer->lost(), Losses{});
            const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
            for (int i = 0; i < 2; i++) {
                const auto ch = ASSERT_NIL_P(
                    this->client->channels.retrieve(channels[i])
                );
                ASSERT_EQ(
                    this->stored(ch, bounds),
                    (std::vector<float>{i == 0 || held ? 9.0f : 1.0f})
                );
            }
        }
}

/// @brief it should skip a frame that the Core holds on each channel that the Core
/// still has, and count only the samples of the deleted channel.
TEST_F(DrainerTest, SkipsAStoredFrameWithADeletedChannelInAGroup) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto drainer = this->drainer();
    std::uint64_t deleted = 0;
    for (const bool alone: {true, false}) {
        SCOPED_TRACE(alone);
        const auto a = create_stored_channel(*this->client);
        const auto b = create_stored_channel(*this->client);
        const auto groups = alone ? std::vector<std::vector<
                                        std::uint32_t>>{{DELETED}, {a.key}, {b.key}}
                                  : std::vector<std::vector<std::uint32_t>>{
                                        {DELETED, a.key},
                                        {b.key}
                                    };
        this->store_timed({a.key}, {start}, 9);
        this->store_timed({b.key}, {start}, 9);
        this->write_spooled(
            this->timed_header(groups),
            {timed_frame(groups, start, 1)}
        );
        ASSERT_TRUE(this->drained(drainer.get()));
        ASSERT_EQ(drainer->lost(), (Losses{.deleted_samples = ++deleted}));
    }
}

/// @brief it should drain the time groups that the authority filter kept, with each
/// time at the position of its group in the writer.
TEST_F(DrainerTest, DrainsTheTimeGroupsThatTheAuthorityFilterKept) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto other = create_stored_channel(*this->client);
    const auto header = this->timed_header({{other.key}, {this->data.key}});
    std::vector<Spooled> frames;
    for (int i = 0; i < 4; i++) {
        const auto t = start + i * x::telem::SECOND;
        const bool partial = i == 1 || i == 2;
        x::telem::Frame fr(2);
        if (!partial) {
            fr.emplace(other.key, x::telem::Series(static_cast<float>(10 + i)));
            fr.emplace_time(0, x::telem::Series(t));
        }
        fr.emplace(this->data.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace_time(1, x::telem::Series(t));
        frames.emplace_back(
            std::move(fr),
            partial ? std::vector{other.key} : std::vector<std::uint32_t>{}
        );
    }
    this->write_spooled(header, frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0, 1, 2, 3}));
    ASSERT_EQ(this->stored(other, bounds), (std::vector<float>{10, 13}));
}

/// @brief it should resume a drain that a Core outage cuts, and store every frame of
/// the segment once.
TEST_F(DrainerTest, ResumesADrainAfterAnOutage) {
    CorePipe pipe(test_client_config().port);
    const auto times = outage_times();
    this->write_segment(times);
    const auto drainer = this->drainer_through(pipe);
    this->cut_during_drain(pipe);
    ASSERT_LE(drainer->lost().frames, 1);
    ASSERT_EQ(
        this->stored(this->data, {times.front(), times.back() + x::telem::MILLISECOND}),
        std::vector<float>(times.size(), 1.5f)
    );
}
}
