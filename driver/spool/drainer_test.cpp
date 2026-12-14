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
#include <filesystem>
#include <fstream>
#include <memory>
#include <thread>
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
        const x::uuid::UUID &cluster
    ) const {
        const auto writer = ASSERT_NIL_P(
            this->spool->open_writer(this->header(cluster))
        );
        for (const auto &t: times) {
            x::telem::Frame fr;
            fr.emplace(this->index.key, x::telem::Series(t));
            fr.emplace(this->data.key, x::telem::Series(1.5f));
            ASSERT_NIL(writer->write(fr));
        }
        ASSERT_NIL(writer->close());
    }

    void write_segment(const std::vector<x::telem::Timestamp> &times) const {
        this->write_segment(times, this->cluster);
    }

    [[nodiscard]] std::unique_ptr<Drainer> drainer() const {
        return std::make_unique<Drainer>(DrainerConfig{
            .spool = this->spool,
            .client = this->client,
            .cluster = this->cluster,
            .poll_interval = x::telem::MILLISECOND * 5,
            .retry = {.base_interval = x::telem::MILLISECOND * 5},
        });
    }
};

/// @brief it should store a segment in the Core and remove it, so the same frames
/// later reach stored data and drop as overlaps.
TEST_F(DrainerTest, DrainsASegmentToTheCore) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const std::vector times{
        start,
        start + x::telem::SECOND,
        start + 2 * x::telem::SECOND
    };
    this->write_segment(times);
    const auto drainer = this->drainer();
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, 0);
    this->write_segment(times);
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, 3);
}

/// @brief it should drop only the frames of a commit that reach stored data, and store
/// the rest.
TEST_F(DrainerTest, DropsOnlyTheFramesThatReachStoredData) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto drainer = this->drainer();
    this->write_segment({start, start + x::telem::SECOND});
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    this->write_segment(
        {start, start + x::telem::SECOND, start + 10 * x::telem::SECOND}
    );
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, 2);
    this->write_segment({start + 10 * x::telem::SECOND});
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, 3);
}

/// @brief it should delete and count a segment of another cluster.
TEST_F(DrainerTest, DeletesASegmentOfAnotherCluster) {
    this->write_segment({x::telem::Timestamp::now()}, x::uuid::create());
    const auto drainer = this->drainer();
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().segments, 1);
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
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, 0);
    // Each frame the Core stored drops as an overlap when it comes again.
    this->write_segment(times);
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, times.size());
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
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, 0);
}

/// @brief it should store the samples of the channels that the Core still has when it
/// deleted another channel of the segment.
TEST_F(DrainerTest, DrainsTheChannelsThatTheCoreStillHas) {
    // The Core has no channel with this key, as after a delete.
    constexpr std::uint32_t deleted = 0x7FFFFFF0;
    auto header = this->header(this->cluster);
    header.channels.push_back(deleted);
    header.indexes.push_back(this->index.key);
    header.data_types.push_back(x::telem::FLOAT32_T);
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const std::vector times{start, start + x::telem::SECOND};
    const auto write = [&] {
        const auto writer = ASSERT_NIL_P(this->spool->open_writer(header));
        for (const auto &t: times) {
            x::telem::Frame fr;
            fr.emplace(this->index.key, x::telem::Series(t));
            fr.emplace(this->data.key, x::telem::Series(1.5f));
            fr.emplace(deleted, x::telem::Series(2.5f));
            ASSERT_NIL(writer->write(fr));
        }
        ASSERT_NIL(writer->close());
    };
    write();
    const auto drainer = this->drainer();
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, 0);
    // Each frame the Core stored drops as an overlap when it comes again.
    write();
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, times.size());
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
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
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
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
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
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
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
    // The first frame reached the Core, so it drops as an overlap when it comes again.
    this->write_segment({start});
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, 1);
}

/// @brief it should count an overlap of a frame that a live writer sent as delivered,
/// and any other overlap as lost.
TEST_F(DrainerTest, CountsAnOverlapOfSentFramesAsDelivered) {
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const std::vector times{
        start,
        start + x::telem::SECOND,
        start + 2 * x::telem::SECOND
    };
    this->write_segment(times);
    {
        const auto drainer = this->drainer();
        ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
        ASSERT_EQ(drainer->lost().frames, 0);
    }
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
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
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
    ASSERT_EVENTUALLY_TRUE(this->spool->segments().empty());
    ASSERT_EQ(drainer->lost().frames, 2);
}

/// @brief it should resume a drain that a Core outage cuts, and store every frame of
/// the segment once.
TEST_F(DrainerTest, ResumesADrainAfterAnOutage) {
    CorePipe pipe(test_client_config().port);
    auto cfg = test_client_config();
    cfg.port = pipe.port;
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    std::vector<x::telem::Timestamp> times;
    times.reserve(50);
    for (int i = 0; i < 50; i++)
        times.push_back(start + i * x::telem::MILLISECOND);
    this->write_segment(times);
    Drainer drainer({
        .spool = this->spool,
        .client = std::make_shared<synnax::Synnax>(cfg),
        .cluster = this->cluster,
        .commit_bytes = 1,
        .poll_interval = x::telem::MILLISECOND * 5,
        .retry = {.base_interval = x::telem::MILLISECOND * 5},
    });
    ASSERT_EVENTUALLY_TRUE(std::filesystem::exists(this->dir / "0.offset"));
    pipe.cut();
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        this->spool->segments().empty(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(5)
    );
    const auto lost = drainer.lost().frames;
    ASSERT_LE(lost, 1);
    // Each frame the Core stored drops as an overlap when it comes again.
    this->write_segment(times);
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        this->spool->segments().empty(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(5)
    );
    ASSERT_EQ(drainer.lost().frames - lost, times.size());
}

/// @brief it should find the first timestamp of a frame in its index channels, or in
/// the time ranges of its series without one.
TEST(FirstTimestampTest, ReadsTheIndexOrTheTimeRange) {
    const Header header{
        .channels = {1, 2},
        .indexes = {1, 1},
        .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
    };
    x::telem::Frame indexed;
    indexed.emplace(1, x::telem::Series(x::telem::Timestamp(30)));
    indexed.emplace(2, x::telem::Series(1.5f));
    ASSERT_EQ(first_timestamp(header, indexed), x::telem::Timestamp(30));
    x::telem::Frame unindexed;
    auto series = x::telem::Series(1.5f);
    series.time_range.start = x::telem::Timestamp(20);
    unindexed.emplace(2, std::move(series));
    ASSERT_EQ(first_timestamp(header, unindexed), x::telem::Timestamp(20));
    x::telem::Frame bare;
    bare.emplace(2, x::telem::Series(1.5f));
    ASSERT_FALSE(first_timestamp(header, bare).has_value());
}
}
