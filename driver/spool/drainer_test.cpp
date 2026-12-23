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
#include <sstream>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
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
    synnax::channel::Channel index;
    synnax::channel::Channel data;

    void SetUp() override {
        this->dir = std::filesystem::temp_directory_path() /
                    ("drainer_test_" + x::uuid::create().to_string());
        this->spool = ASSERT_NIL_P(Spool::open({.dir = this->dir}));
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->cluster = ASSERT_NIL_P(
            x::uuid::UUID::parse(this->client->connectivity->check().cluster_key)
        );
        std::tie(this->index, this->data) = create_indexed_pair(*this->client);
    }

    void TearDown() override {
        this->spool = nullptr;
        std::filesystem::remove_all(this->dir);
    }

    [[nodiscard]] Header header(const x::uuid::UUID &cluster) const {
        return {
            .cluster = cluster,
            .channels = {this->index.key, this->data.key},
            .indexes = {this->index.key, this->index.key},
            .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
            .subject = {.key = "drainer_test", .name = "drainer_test"},
        };
    }

    /// @brief writes a closed segment with one frame at each of the times.
    void write_segment(
        const std::vector<x::telem::Timestamp> &times,
        const Header &header
    ) const {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (const auto &t: times) {
            x::telem::Frame fr;
            fr.emplace(this->index.key, x::telem::Series(t));
            fr.emplace(this->data.key, x::telem::Series(1.5f));
            ASSERT_NIL(writer->write(fr));
        }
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

    /// @brief a channel key that the Core does not have, as after a delete.
    static constexpr std::uint32_t DELETED = 0x7FFFFFF0;

    /// @brief writes a closed segment with one frame at each of the times, which also
    /// holds two samples of DELETED.
    void write_deleted_segment(const std::vector<x::telem::Timestamp> &times) const {
        auto header = this->header(this->cluster);
        header.channels.push_back(DELETED);
        header.indexes.push_back(this->index.key);
        header.data_types.push_back(x::telem::FLOAT32_T);
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (const auto &t: times) {
            x::telem::Frame fr;
            fr.emplace(this->index.key, x::telem::Series(t));
            fr.emplace(this->data.key, x::telem::Series(1.5f));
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

    /// @returns a frame with t on index and value on data, or only the channels of
    /// keys when it is not empty.
    static x::telem::Frame pair_at(
        const synnax::channel::Channel &index,
        const synnax::channel::Channel &data,
        const x::telem::Timestamp t,
        const float value,
        const std::vector<std::uint32_t> &keys = {}
    ) {
        const auto has = [&](const std::uint32_t key) {
            return keys.empty() || std::ranges::find(keys, key) != keys.end();
        };
        x::telem::Frame fr;
        if (has(index.key)) fr.emplace(index.key, x::telem::Series(t));
        if (has(data.key)) fr.emplace(data.key, x::telem::Series(value));
        return fr;
    }

    /// @returns the header of a segment of float channels in groups, none of which has
    /// an index in the segment.
    [[nodiscard]] Header
    timed_header(const std::vector<std::vector<std::uint32_t>> &groups) const {
        auto header = this->header(this->cluster);
        header.channels.clear();
        for (const auto &group: groups)
            header.channels.insert(header.channels.end(), group.begin(), group.end());
        header.indexes.assign(header.channels.size(), 0);
        header.data_types.assign(header.channels.size(), x::telem::FLOAT32_T);
        header.time_groups = groups;
        return header;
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

    /// @brief stores value at each of times on channels, which have no index, through a
    /// live writer.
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
                // The iterator also reads the index of ch.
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
        auto writer = ASSERT_NIL_P(this->client->telem.open_writer(
            absolute_writer_config({this->index.key, this->data.key}, times.front())
        ));
        x::telem::Frame fr;
        fr.emplace(this->index.key, x::telem::Series(times));
        fr.emplace(this->data.key, x::telem::Series(std::vector(times.size(), 1.5f)));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    }

    /// @brief stores samples a millisecond before and after t, so a frame at t
    /// overlaps stored data that holds no sample at t.
    void store_around(const x::telem::Timestamp t) const {
        this->store({t - x::telem::MILLISECOND, t + x::telem::MILLISECOND});
    }

    /// @brief opens the spool again with a disk that counts each sync of a file in
    /// syncs, from zero.
    void count_syncs(const std::shared_ptr<std::atomic<std::size_t>> &syncs) {
        this->spool = nullptr;
        this->spool = ASSERT_NIL_P(
            Spool::open({
                .dir = this->dir,
                .disk = {
                    .sync = [syncs](const x::fs::File &file) {
                        syncs->fetch_add(1);
                        return file.sync();
                    },
                },
            })
        );
        syncs->store(0);
    }

    /// @brief opens the spool again with a hook that calls fn on the drain thread when
    /// the first commit of the segment creates its read offset file.
    void on_first_commit(const std::uint64_t key, std::function<void()> fn) {
        this->spool = nullptr;
        const auto name = std::to_string(key) + ".offset";
        this->spool = ASSERT_NIL_P(
            Spool::open({
                .dir = this->dir,
                .on_create = [name,
                              fn = std::move(fn)](const std::filesystem::path &path) {
                    if (path.filename() == name) fn();
                    return x::errors::NIL;
                },
            })
        );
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
        return std::make_unique<Drainer>(DrainerConfig{
            .spool = this->spool,
            .client = this->client,
            .cluster = this->cluster,
            .poll_interval = x::telem::MILLISECOND * 5,
            .retry = {.base_interval = retry},
        });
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

    /// @returns a drainer that reaches the Core through pipe and commits each frame.
    [[nodiscard]] std::unique_ptr<Drainer> drainer_through(const CorePipe &pipe) const {
        auto cfg = test_client_config();
        cfg.host = "127.0.0.1";
        cfg.port = pipe.port;
        return std::make_unique<Drainer>(DrainerConfig{
            .spool = this->spool,
            .client = std::make_shared<synnax::Synnax>(cfg),
            .cluster = this->cluster,
            .commit_bytes = 1,
            .poll_interval = x::telem::MILLISECOND * 5,
            .retry = {.base_interval = x::telem::MILLISECOND * 5},
        });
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

/// @brief read_samples should read the samples that the Core stores on an index channel
/// inside the bounds, in order and across domains, and none between them.
TEST_F(DrainerTest, ReadSamplesReadsTheIndexSamplesInsideTheBounds) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [&](const int seconds) {
        return start + x::telem::SECOND * seconds;
    };
    this->store({at(1), at(2), at(3)});
    this->store({at(10), at(11)});
    const auto read = [&](const x::telem::TimeRange bounds) {
        return read_samples(this->client->telem, this->index.key, bounds);
    };
    ASSERT_EQ(ASSERT_NIL_P(read({at(2), at(11)})), (std::vector{at(2), at(3), at(10)}));
    ASSERT_TRUE(ASSERT_NIL_P(read({at(4), at(10)})).empty());
}

/// @brief read_samples should read only the times of the samples of a channel with no
/// index, and not a time that the Core stores only for another channel of its group.
TEST_F(DrainerTest, ReadSamplesReadsTheTimesOfAChannelWithNoIndex) {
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
    const auto read = [&](const synnax::channel::Channel &ch) {
        return read_samples(
            this->client->telem,
            ch.key,
            {start, start + x::telem::MINUTE}
        );
    };
    ASSERT_EQ(ASSERT_NIL_P(read(a)), (std::vector{start, next}));
    ASSERT_EQ(ASSERT_NIL_P(read(b)), std::vector{next});
}

/// @brief read_samples should return the error of a read that the Core refuses.
TEST_F(DrainerTest, ReadSamplesReturnsTheErrorOfARefusedRead) {
    const auto now = x::telem::Timestamp::now();
    // The Core has no channel with the key 1000.
    ASSERT_OCCURRED_AS_P(
        read_samples(this->client->telem, 1000, {now, now + x::telem::SECOND}),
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
    this->spool = nullptr;
    auto failed = std::make_shared<std::atomic<bool>>(false);
    this->spool = ASSERT_NIL_P(
        Spool::open({
            .dir = this->dir,
            .disk = {
                .remove = [failed](const std::filesystem::path &path) {
                    if (const auto err = x::fs::remove(path)) return err;
                    if (path.extension() != ".seg" || failed->exchange(true))
                        return x::errors::NIL;
                    return x::errors::Error(
                        x::fs::FS_ERROR,
                        "failed to sync directory"
                    );
                },
            },
        })
    );
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_TRUE(failed->load());
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should delete and count a segment of another cluster.
TEST_F(DrainerTest, DeletesASegmentOfAnotherCluster) {
    this->write_segment({x::telem::Timestamp::now()}, x::uuid::create());
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().segments, 1);
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should count a segment of another cluster whose file a failed remove
/// deleted.
TEST_F(DrainerTest, CountsASegmentOfAnotherClusterWhoseRemoveFailed) {
    this->write_segment({x::telem::Timestamp::now()}, x::uuid::create());
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        Spool::open({
            .dir = this->dir,
            .disk = {
                .remove = [](const std::filesystem::path &path) {
                    if (const auto err = x::fs::remove(path)) return err;
                    if (path.extension() != ".seg") return x::errors::NIL;
                    return x::errors::Error(
                        x::fs::FS_ERROR,
                        "failed to sync directory"
                    );
                },
            },
        })
    );
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EVENTUALLY_EQ(drainer->lost().segments, 1);
    ASSERT_EQ(drainer->lost().frames, 0);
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
        .channels = {this->index.key, this->data.key},
        .start = start,
        .authorities = {1},
        .subject = {.key = "holder", .name = "holder"},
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

/// @brief it should drain the segments of other channels while a live writer holds
/// the channels of an earlier segment.
TEST_F(DrainerTest, DrainsPastASegmentThatALiveWriterHolds) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto holder = ASSERT_NIL_P(this->client->telem.open_writer({
        .channels = {this->index.key, this->data.key},
        .start = start,
        .authorities = {x::control::AUTHORITY_ABSOLUTE},
        .subject = {.key = "holder", .name = "holder"},
    }));
    this->write_segment({start});
    const auto [index, data] = create_indexed_pair(*this->client);
    {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer({
            .cluster = this->cluster,
            .channels = {index.key, data.key},
            .indexes = {index.key, index.key},
            .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
            .subject = {.key = "other", .name = "other"},
        }));
        x::telem::Frame fr;
        fr.emplace(index.key, x::telem::Series(start));
        fr.emplace(data.key, x::telem::Series(1.5f));
        ASSERT_NIL(writer->write(fr));
        ASSERT_NIL(writer->close());
    }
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
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(Spool::open({.dir = this->dir}));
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
    const auto create = [this](const std::string &name) {
        return create_indexed_channel(
            *this->client,
            name,
            x::telem::FLOAT32_T,
            this->index.key
        );
    };
    const auto first_only = create("first_only");
    const auto second_only = create("second_only");
    const auto write = [&](const synnax::channel::Channel &own,
                           const std::vector<x::telem::Timestamp> &times) {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer({
            .cluster = this->cluster,
            .channels = {this->index.key, this->data.key, own.key},
            .indexes = {this->index.key, this->index.key, this->index.key},
            .data_types =
                {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T, x::telem::FLOAT32_T},
            .subject = {.key = own.name, .name = own.name},
        }));
        for (const auto &t: times) {
            x::telem::Frame fr;
            fr.emplace(this->index.key, x::telem::Series(t));
            fr.emplace(this->data.key, x::telem::Series(1.5f));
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
        .subject = {.key = "holder", .name = "holder"},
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
    const auto drainer = std::make_unique<Drainer>(DrainerConfig{
        .spool = this->spool,
        .client = this->client,
        .cluster = this->cluster,
        .poll_interval = x::telem::MILLISECOND * 5,
        .on_peek = [&](std::uint64_t) { ++peeks; },
    });
    // Two passes saw the segment and held it back.
    ASSERT_EVENTUALLY_GE(peeks.load(), 2);
    ASSERT_EQ(this->spool->segments().size(), 1);
    ASSERT_FALSE(order.blocked(forwarder, {this->data.key}, at(0)));
    auto writer = ASSERT_NIL_P(this->client->telem.open_writer({
        .channels = {this->index.key, this->data.key},
        .start = at(0),
        .subject = {.key = "forwarder", .name = "forwarder"},
        .enable_auto_commit = false,
    }));
    for (const auto t: {at(0), at(1)}) {
        x::telem::Frame fr;
        fr.emplace(this->index.key, x::telem::Series(t));
        fr.emplace(this->data.key, x::telem::Series(1.5f));
        ASSERT_NIL(writer.write(fr));
    }
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    order.set_done(forwarder);
    order.remove_segment(1000);
    ASSERT_TRUE(this->drained());
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should wait for a forwarder whose earliest mark comes first while its
/// later mark on another channel crosses the segment of the drainer, and then drain.
TEST_F(DrainerTest, FinishesWithAForwarderWhoseMarksCrossASegment) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    this->write_segment({at(2), at(3)});
    const auto key = this->spool->segments().at(0);
    auto &order = this->spool->order();
    order.mark_segment(key, Order::DRAINER, this->index.key, at(2));
    order.mark_segment(key, Order::DRAINER, this->data.key, at(2));
    const auto forwarder = order.owner();
    order.mark_segment(1000, forwarder, this->index.key, at(1));
    order.mark_segment(1001, forwarder, this->data.key, at(4));
    std::atomic<int> peeks = 0;
    const auto drainer = std::make_unique<Drainer>(DrainerConfig{
        .spool = this->spool,
        .client = this->client,
        .cluster = this->cluster,
        .poll_interval = x::telem::MILLISECOND * 5,
        .on_peek = [&](std::uint64_t) { ++peeks; },
    });
    ASSERT_EVENTUALLY_GE(peeks.load(), 2);
    ASSERT_EQ(this->spool->segments().size(), 1);
    // The forwarder goes first, and the drainer finishes once it has sent.
    ASSERT_FALSE(order.blocked(forwarder, {this->index.key}, at(1)));
    order.remove_segment(1000);
    order.remove_segment(1001);
    ASSERT_TRUE(this->drained());
    ASSERT_EQ(drainer->lost().frames, 0);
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
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        Spool::open({
            .dir = this->dir,
            .on_create =
                [this, done, once, task = run.task](const std::filesystem::path &path) {
                    if (path.extension() == ".offset" && !once->exchange(true))
                        done->set_value(this->spool->claim([&](const Header &h) {
                            return h.task == task;
                        }));
                    return x::errors::NIL;
                },
        })
    );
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
    x::telem::Frame live;
    live.emplace(this->index.key, x::telem::Series(at(6)));
    live.emplace(this->data.key, x::telem::Series(1.5f));
    frames.push_back(std::move(live));
    const auto header = this->header(this->cluster);
    const auto time = [&header](const x::telem::Frame &fr) {
        return first_timestamp(header, fr).value_or(x::telem::Timestamp(0));
    };
    std::ranges::sort(frames, [&](const auto &a, const auto &b) {
        return time(a) < time(b);
    });
    auto writer = ASSERT_NIL_P(this->client->telem.open_writer(absolute_writer_config(
        {this->index.key, this->data.key},
        time(frames.front()),
        "task"
    )));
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
    Drainer drainer({
        .spool = this->spool,
        .client = this->client,
        .cluster = this->cluster,
        .poll_interval = x::telem::MILLISECOND * 5,
        .on_peek = [&](const std::uint64_t key) {
            if (key != keys.front() || peeked.exchange(true)) return;
            claimed = this->spool->claim([&](const Header &h) {
                return h.task == run.task;
            });
            done = true;
        },
    });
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
/// deleted another channel of the segment.
TEST_F(DrainerTest, DrainsTheChannelsThatTheCoreStillHas) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const std::vector times{start, start + x::telem::SECOND};
    this->write_deleted_segment(times);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_EQ(drainer->lost().deleted_samples, 2 * times.size());
    // Each frame that the Core stores counts as delivered when it comes again, with
    // the samples of the deleted channel that it holds.
    this->write_deleted_segment(times);
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_EQ(drainer->lost().deleted_samples, 4 * times.size());
}

/// @brief it should report the samples of a channel that the Core deleted during an
/// outage, which it drops while it sends the rest of the segment.
TEST_F(DrainerTest, ReportsTheSamplesOfADeletedChannel) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    this->write_deleted_segment({start, start + x::telem::SECOND});
    auto reported = std::make_shared<std::atomic<std::uint64_t>>(0);
    Drainer drainer({
        .spool = this->spool,
        .client = this->client,
        .cluster = this->cluster,
        .poll_interval = x::telem::MILLISECOND * 5,
        .on_loss = [reported](const Losses &lost, const std::vector<BadSegment> &) {
            reported->store(lost.deleted_samples);
        },
    });
    ASSERT_TRUE(this->drained());
    ASSERT_EVENTUALLY_EQ(reported->load(), 4);
    ASSERT_EQ(drainer.lost().deleted_samples, 4);
    ASSERT_EQ(drainer.lost().frames, 0);
}

/// @brief it should count the deleted samples of a refused commit once, as it sends
/// its frames one at a time, and not count them for the frame that the Core refuses.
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
    const auto key = this->spool->segments().at(0);
    const auto failed = std::make_shared<std::atomic<bool>>(false);
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        Spool::open({
            .dir = this->dir,
            .on_create = [name = std::to_string(key) + ".offset",
                          failed](const std::filesystem::path &path) {
                if (path.filename() != name || failed->exchange(true))
                    return x::errors::NIL;
                return x::errors::Error("test.disk", "disk failed");
            },
        })
    );
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_TRUE(failed->load());
    // The Core stored the frames before the failure, so they count as delivered once
    // when they come again.
    ASSERT_EQ(drainer->lost().frames, 0);
    ASSERT_EQ(drainer->lost().deleted_samples, 2 * times.size());
}

/// @brief it should close its writer and open one on the channels that the
/// authority filter kept when the dropped channels of a frame change.
TEST_F(DrainerTest, OpensOnTheKeptChannelsWhenTheDroppedChannelsChange) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    std::vector<Spooled> frames;
    for (int i = 0; i < 6; i++) {
        const auto t = start + i * x::telem::SECOND;
        const auto value = static_cast<float>(i);
        if (i == 2 || i == 3)
            frames.emplace_back(
                pair_at(this->index, this->data, t, value, {this->index.key}),
                std::vector{this->data.key}
            );
        else
            frames.emplace_back(
                pair_at(this->index, this->data, t, value),
                std::vector<std::uint32_t>{}
            );
    }
    this->write_spooled(this->header(this->cluster), frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    ASSERT_EQ(
        this->stored(this->data, {start, start + 10 * x::telem::SECOND}),
        (std::vector<float>{0, 1, 4, 5})
    );
}

/// @brief it should send the frames before a change of the dropped channels when the
/// next frame waits for an earlier forwarder, and go on with the new channels after.
TEST_F(DrainerTest, SendsTheFramesBeforeAChangeThatWaitsForAForwarder) {
    const auto s = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto at = [s](const int i) { return s + i * x::telem::SECOND; };
    this->write_spooled(
        this->header(this->cluster),
        {
            {pair_at(this->index, this->data, at(0), 0), {}},
            {pair_at(this->index, this->data, at(2), 2, {this->index.key}),
             {this->data.key}},
        }
    );
    auto &order = this->spool->order();
    const auto forwarder = order.owner();
    order.mark_segment(1000, forwarder, this->data.key, at(1));
    order.set_waiting(forwarder, at(1));
    const auto drainer = this->drainer();
    const x::telem::TimeRange bounds{s, at(10)};
    ASSERT_EVENTUALLY_EQ(this->stored(this->data, bounds).size(), 1);
    ASSERT_EQ(this->spool->segments().size(), 1);
    auto writer = ASSERT_NIL_P(this->client->telem.open_writer(
        absolute_writer_config({this->index.key, this->data.key}, at(1))
    ));
    ASSERT_NIL(writer.write(pair_at(this->index, this->data, at(1), 1)));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    order.set_done(forwarder);
    order.remove_segment(1000);
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0, 1}));
}

/// @brief it should drop and count the samples of a channel whose index the authority
/// filter dropped, so it never writes a channel without its index.
TEST_F(DrainerTest, DropsTheChannelsOfADroppedIndex) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto reported = std::make_shared<std::atomic<std::uint64_t>>(0);
    this->write_spooled(
        this->header(this->cluster),
        {
            {pair_at(this->index, this->data, start, 0), {}},
            {pair_at(
                 this->index,
                 this->data,
                 start + x::telem::SECOND,
                 1,
                 {this->data.key}
             ),
             {this->index.key}},
            {pair_at(this->index, this->data, start + 2 * x::telem::SECOND, 2), {}},
        }
    );
    Drainer drainer({
        .spool = this->spool,
        .client = this->client,
        .cluster = this->cluster,
        .poll_interval = x::telem::MILLISECOND * 5,
        .on_loss = [reported](const Losses &lost, const std::vector<BadSegment> &) {
            reported->store(lost.uncontrolled_samples);
        },
    });
    ASSERT_TRUE(this->drained());
    ASSERT_EQ(drainer.lost(), Losses{.uncontrolled_samples = 1});
    ASSERT_EVENTUALLY_EQ(reported->load(), 1);
    ASSERT_EQ(
        this->stored(this->data, {start, start + 10 * x::telem::SECOND}),
        (std::vector<float>{0, 2})
    );
}

/// @brief it should send the groups of a frame whose index the authority filter kept
/// while it drops the channels of a dropped index, also when it sends the frames one
/// at a time after the Core refuses their commit.
TEST_F(DrainerTest, SendsTheOtherGroupsOfAFrameWithADroppedIndex) {
    const auto [index2, data2] = create_indexed_pair(*this->client);
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    Header header = this->header(this->cluster);
    header.channels.insert(header.channels.end(), {index2.key, data2.key});
    header.indexes.insert(header.indexes.end(), {index2.key, index2.key});
    header.data_types.insert(
        header.data_types.end(),
        {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T}
    );
    const auto at = [&](const int i, const std::vector<std::uint32_t> &keys = {}) {
        const auto t = start + i * x::telem::SECOND;
        auto fr = pair_at(this->index, this->data, t, static_cast<float>(i), keys);
        for (auto [key, series]:
             pair_at(index2, data2, t, static_cast<float>(10 + i), keys))
            fr.emplace(key, series.shallow_copy());
        return fr;
    };
    const std::vector<std::uint32_t> drops_index = {this->index.key};
    const std::vector<std::uint32_t> without_index = {
        this->data.key,
        index2.key,
        data2.key
    };
    this->write_spooled(
        header,
        {
            {at(0), {}},
            {at(1, without_index), drops_index},
            {at(2, {this->data.key}), drops_index},
            {at(3, without_index), drops_index},
        }
    );
    // The Core refuses the commit of the frames at 1 to 3 for the overlap at 3, and
    // holds no sample at 3.
    {
        const auto t = start + 3 * x::telem::SECOND;
        auto writer = ASSERT_NIL_P(this->client->telem.open_writer(
            absolute_writer_config({index2.key, data2.key}, t - x::telem::MILLISECOND)
        ));
        x::telem::Frame fr;
        fr.emplace(
            index2.key,
            x::telem::Series(
                std::vector{t - x::telem::MILLISECOND, t + x::telem::MILLISECOND}
            )
        );
        fr.emplace(data2.key, x::telem::Series(std::vector{98.0f, 99.0f}));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    }
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    // The frame at 3 counts only in frames.
    ASSERT_EQ(drainer->lost(), (Losses{.frames = 1, .uncontrolled_samples = 2}));
    const x::telem::TimeRange bounds{start, start + 10 * x::telem::SECOND};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0}));
    ASSERT_EQ(this->stored(data2, bounds), (std::vector<float>{10, 11, 98, 99}));
}

/// @brief it should drop and count a frame that the Core rejects as not valid.
TEST_F(DrainerTest, CountsFramesTheCoreRejects) {
    const auto writer = ASSERT_NIL_P(this->spool->open_writer({
        .cluster = this->cluster,
        .channels = {this->index.key, this->data.key},
        .indexes = {this->index.key, this->index.key},
        .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
    }));
    x::telem::Frame fr;
    // Two samples of the index and one of its data channel, which the Core rejects.
    fr.emplace(
        this->index.key,
        x::telem::Series(
            std::vector{
                x::telem::Timestamp::now() - x::telem::HOUR,
                x::telem::Timestamp::now() - x::telem::HOUR + x::telem::SECOND,
            }
        )
    );
    fr.emplace(this->data.key, x::telem::Series(1.5f));
    ASSERT_NIL(writer->write(fr));
    ASSERT_NIL(writer->close());
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 1);
}

/// @brief it should set aside a segment that fails its checks.
TEST_F(DrainerTest, SetsAsideABadSegment) {
    this->write_segment({x::telem::Timestamp::now() - x::telem::HOUR});
    const auto key = this->spool->segments().at(0);
    const auto path = this->dir / (std::to_string(key) + ".seg");
    {
        std::fstream file(path, std::ios::in | std::ios::out | std::ios::binary);
        file.seekp(-20, std::ios::end);
        file.put('\xff');
    }
    auto reported = std::make_shared<std::atomic<std::size_t>>(0);
    const Drainer drainer({
        .spool = this->spool,
        .client = this->client,
        .cluster = this->cluster,
        .poll_interval = x::telem::MILLISECOND * 5,
        .on_loss = [reported](const Losses &, const std::vector<BadSegment> &bad) {
            reported->store(bad.size());
        },
    });
    ASSERT_EVENTUALLY_EQ(reported->load(), 1);
    ASSERT_EQ(this->spool->bad_segments().size(), 1);
    ASSERT_TRUE(this->spool->segments().empty());
}

/// @brief it should report a damaged tail that it finds in a segment that a failed
/// writer left without a close record.
TEST_F(DrainerTest, ReportsADamagedTailItFindsWhileItRuns) {
    const auto failing = std::make_shared<std::atomic<bool>>(false);
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        Spool::open({
            .dir = this->dir,
            .on_sync = [failing](const x::errors::Error &err) {
                if (failing->load())
                    return x::errors::Error("test.disk", "disk failed");
                return err;
            },
        })
    );
    {
        const auto writer = ASSERT_NIL_P(
            this->spool->open_writer(this->header(this->cluster))
        );
        x::telem::Frame fr;
        fr.emplace(this->index.key, x::telem::Series(x::telem::Timestamp::now()));
        fr.emplace(this->data.key, x::telem::Series(1.5f));
        ASSERT_NIL(writer->write(fr));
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
    const Drainer drainer({
        .spool = this->spool,
        .client = this->client,
        .cluster = this->cluster,
        .poll_interval = x::telem::MILLISECOND * 5,
        .on_loss = [reported](const Losses &, const std::vector<BadSegment> &) {
            reported->store(true);
        },
    });
    ASSERT_TRUE(this->drained());
    ASSERT_EQ(this->spool->cut(), 3);
    ASSERT_EVENTUALLY_TRUE(reported->load());
}

/// @brief it should drop and count a frame with no timestamp, since the Core cannot
/// place it.
TEST_F(DrainerTest, CountsAFrameWithNoTimestamp) {
    {
        const auto writer = ASSERT_NIL_P(
            this->spool->open_writer(this->header(this->cluster))
        );
        x::telem::Frame fr;
        fr.emplace(this->data.key, x::telem::Series(1.5f));
        ASSERT_NIL(writer->write(fr));
        ASSERT_NIL(writer->close());
    }
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost().frames, 1);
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
    const auto key = this->spool->segments().at(0);
    {
        std::fstream file(
            this->dir / (std::to_string(key) + ".seg"),
            std::ios::in | std::ios::out | std::ios::binary
        );
        file.seekp(-20, std::ios::end);
        file.put('\xff');
    }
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
            // The Core refuses a data series longer than its index series.
            x::telem::Frame fr;
            fr.emplace(this->index.key, x::telem::Series(start + i * x::telem::SECOND));
            fr.emplace(this->data.key, x::telem::Series(std::vector{1.5f, 2.5f}));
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

/// @brief it should drain the frame of the v1 fixture, whose segment has no time
/// groups, by its index channel.
TEST_F(DrainerTest, DrainsTheFrameOfTheV1Fixture) {
    const auto fixture = this->dir / "fixture";
    std::filesystem::create_directories(fixture);
    std::filesystem::copy_file(
        std::filesystem::path("driver/spool/testdata/v1_segment.bin"),
        fixture / "0.seg"
    );
    x::telem::Frame read;
    {
        const auto v1 = ASSERT_NIL_P(Spool::open({.dir = fixture}));
        const auto reader = ASSERT_NIL_P(v1->open_reader(0));
        ASSERT_TRUE(reader->header.time_groups.empty());
        read = ASSERT_NIL_P(reader->read()).value();
    }
    std::filesystem::remove_all(fixture);
    // The fixture holds a timestamp, a float32, and a string channel, so the frame
    // goes to channels of the same types that the Core has.
    const auto strings = create_indexed_channel(
        *this->client,
        "strings",
        x::telem::STRING_T,
        this->index.key
    );
    const std::vector keys{this->index.key, this->data.key, strings.key};
    x::telem::Frame fr(read.size());
    for (std::size_t i = 0; i < read.size(); i++)
        fr.emplace(keys[i], read.series->at(i).shallow_copy());
    Header header = this->header(this->cluster);
    header.channels = keys;
    header.indexes = {this->index.key, this->index.key, this->index.key};
    header
        .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T, x::telem::STRING_T};
    this->write_spooled(header, {Spooled(std::move(fr), {})});
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    ASSERT_EQ(
        this->stored(this->data, x::telem::TimeRange(0, 100)),
        (std::vector<float>{1.5, 2.5})
    );
}

/// @brief it should drain a time group whose index is not a channel of the segment,
/// with the time of the group.
TEST_F(DrainerTest, DrainsATimeGroupWithNoIndexInTheSegment) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    Header header = this->header(this->cluster);
    header.channels = {this->data.key};
    header.indexes = {0};
    header.data_types = {x::telem::FLOAT32_T};
    header.time_groups = {{this->data.key}};
    std::vector<Spooled> frames;
    for (int i = 0; i < 3; i++) {
        x::telem::Frame fr(1);
        fr.emplace(this->data.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace_time(0, x::telem::Series(start + i * x::telem::SECOND));
        frames.emplace_back(std::move(fr), std::vector<std::uint32_t>{});
    }
    this->write_spooled(header, frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    ASSERT_EQ(
        this->stored(this->data, {start, start + x::telem::HOUR}),
        (std::vector<float>{0, 1, 2})
    );
}

/// @brief it should prune a deleted channel from three time groups, move the time of
/// each group that is left to its new position, and keep those positions when it
/// sends only one group of a frame after a refused commit.
TEST_F(DrainerTest, MovesTheTimesOfPrunedTimeGroupsOnce) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto [other_index, other] = create_indexed_pair(*this->client);
    // The Core holds the first group of the second frame.
    {
        auto live = ASSERT_NIL_P(this->client->telem.open_writer(absolute_writer_config(
            {this->index.key, this->data.key},
            start + x::telem::SECOND
        )));
        ASSERT_NIL(
            live.write(pair_at(this->index, this->data, start + x::telem::SECOND, 9))
        );
        ASSERT_NIL_P(live.commit());
        ASSERT_NIL(live.close());
    }
    Header header = this->header(this->cluster);
    header.channels = {this->data.key, DELETED, other.key};
    header.indexes = {0, 0, 0};
    header.data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T, x::telem::FLOAT32_T};
    header.time_groups = {{this->data.key}, {DELETED}, {other.key}};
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

/// @brief it should drain time groups whose channels have an index behind a live
/// writer of that index, which stored later samples, and lose no frame.
TEST_F(DrainerTest, DrainsTimeGroupsBehindALiveWriterOfTheirIndex) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto [other_index, other] = create_indexed_pair(*this->client);
    {
        auto live = ASSERT_NIL_P(this->client->telem.open_writer(absolute_writer_config(
            {this->index.key, this->data.key},
            start + 10 * x::telem::SECOND
        )));
        ASSERT_NIL(live.write(
            pair_at(this->index, this->data, start + 10 * x::telem::SECOND, 9)
        ));
        ASSERT_NIL_P(live.commit());
        ASSERT_NIL(live.close());
    }
    Header header = this->header(this->cluster);
    header.channels = {this->data.key, other.key};
    header.indexes = {0, 0};
    header.data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T};
    header.time_groups = {{this->data.key}, {other.key}};
    std::vector<Spooled> frames;
    for (int i = 0; i < 3; i++) {
        const auto t = start + i * x::telem::SECOND;
        x::telem::Frame fr(2);
        fr.emplace(this->data.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace(other.key, x::telem::Series(static_cast<float>(10 + i)));
        fr.emplace_time(0, x::telem::Series(t));
        fr.emplace_time(1, x::telem::Series(t + x::telem::MILLISECOND * 500));
        frames.emplace_back(std::move(fr), std::vector<std::uint32_t>{});
    }
    this->write_spooled(header, frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0, 1, 2, 9}));
    ASSERT_EQ(this->stored(other, bounds), (std::vector<float>{10, 11, 12}));
}

/// @brief it should skip a frame of time groups whose index the Core stores at the time
/// of each group, send the frames around it, and send the group of a frame whose index
/// the Core does not store at its time.
TEST_F(DrainerTest, SkipsAFrameOfTimeGroupsThatTheCoreStores) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto [other_index, other] = create_indexed_pair(*this->client);
    const auto store_pair = [this](
                                const synnax::channel::Channel &index,
                                const synnax::channel::Channel &data,
                                const x::telem::Timestamp t,
                                const float value
                            ) {
        auto live = ASSERT_NIL_P(this->client->telem.open_writer(
            absolute_writer_config({index.key, data.key}, t)
        ));
        ASSERT_NIL(live.write(pair_at(index, data, t, value)));
        ASSERT_NIL_P(live.commit());
        ASSERT_NIL(live.close());
    };
    store_pair(this->index, this->data, start + x::telem::SECOND, 9);
    store_pair(other_index, other, start + x::telem::MILLISECOND * 1500, 19);
    // The Core stores the time of the first group of the last frame, not of its second.
    store_pair(this->index, this->data, start + 3 * x::telem::SECOND, 39);
    Header header = this->header(this->cluster);
    header.channels = {this->data.key, other.key};
    header.indexes = {0, 0};
    header.data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T};
    header.time_groups = {{this->data.key}, {other.key}};
    std::vector<Spooled> frames;
    for (int i = 0; i < 4; i++) {
        const auto t = start + i * x::telem::SECOND;
        x::telem::Frame fr(2);
        fr.emplace(this->data.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace(other.key, x::telem::Series(static_cast<float>(10 + i)));
        fr.emplace_time(0, x::telem::Series(t));
        fr.emplace_time(1, x::telem::Series(t + x::telem::MILLISECOND * 500));
        frames.emplace_back(std::move(fr), std::vector<std::uint32_t>{});
    }
    this->write_spooled(header, frames);
    const auto drainer = this->drainer();
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{0, 9, 2, 39}));
    ASSERT_EQ(this->stored(other, bounds), (std::vector<float>{10, 19, 12, 13}));
}

/// @brief it should skip a frame of channels with no index that the Core stores at the
/// time of each group, send the frames around it, and count as refused a frame that
/// falls between the samples that the Core stores.
TEST_F(DrainerTest, SkipsAFrameWithNoIndexThatTheCoreStores) {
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
    header.indexes.push_back(0);
    header.data_types.push_back(x::telem::STRING_T);
    header.time_groups = {{name.key}};
    x::telem::Frame fr;
    const std::vector times{at(0), at(1), at(2), at(3)};
    fr.emplace(this->index.key, x::telem::Series(times));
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

/// @brief it should send a channel with no index that the Core lacks when the Core
/// stores the time of the frame on another channel of its group.
TEST_F(DrainerTest, SendsAChannelWithNoIndexThatTheCoreLacksOfAStoredGroup) {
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
/// has, and send the one that the Core misses, for groups that
/// the authority filter dropped in whole or in part and for groups with no samples.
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

/// @brief it should skip a frame of two index channels and no time groups when the Core
/// holds the time of each index, and send the one that the Core lacks.
TEST_F(DrainerTest, ChecksEachIndexChannelOfAFrameWithNoTimeGroups) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto [other_index, other] = create_indexed_pair(*this->client);
    auto header = this->header(this->cluster);
    header.channels = {this->index.key, this->data.key, other_index.key, other.key};
    header
        .indexes = {this->index.key, this->index.key, other_index.key, other_index.key};
    header.data_types = {
        x::telem::TIMESTAMP_T,
        x::telem::FLOAT32_T,
        x::telem::TIMESTAMP_T,
        x::telem::FLOAT32_T
    };
    const auto spool_frame = [&](const x::telem::Timestamp t) {
        auto fr = pair_at(this->index, this->data, t, 1);
        fr.emplace(other_index.key, x::telem::Series(t));
        fr.emplace(other.key, x::telem::Series(1.0f));
        this->write_spooled(header, {Spooled(std::move(fr), {})});
    };
    const auto drainer = this->drainer();
    spool_frame(start);
    ASSERT_TRUE(this->drained(drainer.get()));
    spool_frame(start);
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    this->store({start + x::telem::SECOND});
    spool_frame(start + x::telem::SECOND);
    ASSERT_TRUE(this->drained(drainer.get()));
    ASSERT_EQ(drainer->lost(), Losses{});
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    ASSERT_EQ(this->stored(this->data, bounds), (std::vector<float>{1, 1.5}));
    ASSERT_EQ(this->stored(other, bounds), (std::vector<float>{1, 1}));
}

/// @brief it should drain a time group that holds a channel with an index and a channel
/// with none, and skip its frames once the Core stores them.
TEST_F(DrainerTest, DrainsATimeGroupWithAndWithoutAnIndex) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto other = create_stored_channel(*this->client);
    const std::vector<std::vector<std::uint32_t>> groups{{this->data.key, other.key}};
    const std::vector<Spooled> frames{
        timed_frame(groups, start, 1),
        timed_frame(groups, start + x::telem::SECOND, 2),
    };
    const auto drainer = this->drainer();
    const x::telem::TimeRange bounds{start, start + x::telem::HOUR};
    for (int i = 0; i < 2; i++) {
        this->write_spooled(this->timed_header(groups), frames);
        ASSERT_TRUE(this->drained(drainer.get()));
        ASSERT_EQ(drainer->lost(), Losses{}) << "drain " << i;
        for (const auto &ch: {this->data, other})
            ASSERT_EQ(this->stored(ch, bounds), (std::vector<float>{1, 2}));
    }
}

/// @brief it should drain the time groups that the authority filter kept, with each
/// time at the position of its group in the writer.
TEST_F(DrainerTest, DrainsTheTimeGroupsThatTheAuthorityFilterKept) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    auto [other_index, other] = create_indexed_pair(*this->client);
    Header header = this->header(this->cluster);
    header.channels = {other.key, this->data.key};
    header.indexes = {0, 0};
    header.data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T};
    header.time_groups = {{other.key}, {this->data.key}};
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
