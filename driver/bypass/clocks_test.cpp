// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <fstream>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/fs/fs.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/clocks.h"

namespace driver::bypass {
namespace {
synnax::channel::Channel index_channel(const synnax::channel::Key key) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.is_index = true;
    return ch;
}

synnax::channel::Channel
data_channel(const synnax::channel::Key key, const synnax::channel::Key index = 0) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.index = index;
    return ch;
}
}

class ClocksTest : public ::testing::Test {
protected:
    std::filesystem::path dir;
    std::filesystem::path path;

    void SetUp() override {
        this->dir = std::filesystem::temp_directory_path() /
                    ("channel_clocks_" + x::uuid::create().to_string());
        std::filesystem::create_directories(this->dir);
        this->path = this->dir / CLOCKS_FILE;
    }

    void TearDown() override { std::filesystem::remove_all(this->dir); }

    void write_record(const std::uint8_t type, const std::string &payload) const {
        auto writer = ASSERT_NIL_P(
            journal::Writer::open({.path = this->path, .magic = CLOCKS_MAGIC})
        );
        ASSERT_NIL(writer->write({.type = CLUSTER_TYPE, .payload = "cluster"}));
        ASSERT_NIL(writer->write({.type = type, .payload = payload}));
        ASSERT_NIL(writer->close());
    }
};

/// @brief it should return the clocks of known channels after a restart: the index of
/// a channel, its own key for an index, and zero for neither.
TEST_F(ClocksTest, KnownChannelsAfterRestart) {
    {
        const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
        ASSERT_NIL(
            clocks->set({index_channel(1), data_channel(2, 1), data_channel(3)})
        );
    }
    const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
    const auto got = clocks->get({1, 2, 3, 4});
    ASSERT_EQ(got.size(), 3);
    ASSERT_EQ(got.at(1), 1);
    ASSERT_EQ(got.at(2), 1);
    ASSERT_EQ(got.at(3), 0);
}

/// @brief it should hold no clocks and write no file before the first set.
TEST_F(ClocksTest, NoFile) {
    const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
    ASSERT_TRUE(clocks->get({1}).empty());
    ASSERT_FALSE(std::filesystem::exists(this->path));
}

/// @brief it should not replace the file when no clock changes.
TEST_F(ClocksTest, KeepsTheFileWhenNothingChanges) {
    const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
    ASSERT_NIL(clocks->set({data_channel(2, 1)}));
    std::filesystem::remove(this->path);
    ASSERT_NIL(clocks->set({data_channel(2, 1)}));
    ASSERT_FALSE(std::filesystem::exists(this->path));
    ASSERT_NIL(clocks->set({data_channel(2, 5)}));
    ASSERT_TRUE(std::filesystem::exists(this->path));
}

/// @brief it should drop the clocks that another cluster gave.
TEST_F(ClocksTest, DropsAnotherCluster) {
    {
        const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "other"));
        ASSERT_NIL(clocks->set({data_channel(2, 1)}));
    }
    const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
    ASSERT_TRUE(clocks->get({2}).empty());
}

/// @brief it should forget the least recently set channel past the maximum, also
/// across a restart.
TEST_F(ClocksTest, EvictsLeastRecentlySet) {
    {
        const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster", 2));
        ASSERT_NIL(clocks->set({data_channel(1, 10)}));
        ASSERT_NIL(clocks->set({data_channel(2, 20)}));
        ASSERT_NIL(clocks->set({data_channel(3, 30)}));
        ASSERT_TRUE(clocks->get({1}).empty());
    }
    const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster", 2));
    const auto got = clocks->get({1, 2, 3});
    ASSERT_EQ(got.size(), 2);
    ASSERT_EQ(got.at(2), 20);
    ASSERT_EQ(got.at(3), 30);
}

/// @brief it should open empty with CORRUPT when a record has a bad size, and move
/// the file aside at the next save.
TEST_F(ClocksTest, CorruptRecord) {
    this->write_record(CLOCK_TYPE, "short");
    const auto [clocks, err] = Clocks::open(this->path, "cluster");
    ASSERT_MATCHES(err, journal::CORRUPT);
    ASSERT_NE(clocks, nullptr);
    ASSERT_TRUE(clocks->get({1}).empty());
    ASSERT_NIL(clocks->set({data_channel(2, 1)}));
    ASSERT_TRUE(std::filesystem::exists(Clocks::damaged_path(this->path)));
    const auto reopened = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
    ASSERT_EQ(reopened->get({2}).at(2), 1);
}

/// @brief it should open empty with CORRUPT when the file is cut off.
TEST_F(ClocksTest, CutFile) {
    {
        const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
        ASSERT_NIL(clocks->set({data_channel(2, 1), data_channel(3, 1)}));
    }
    std::filesystem::resize_file(
        this->path,
        std::filesystem::file_size(this->path) - 3
    );
    const auto [clocks, err] = Clocks::open(this->path, "cluster");
    ASSERT_MATCHES(err, journal::CORRUPT);
    ASSERT_TRUE(clocks->get({2, 3}).empty());
}

/// @brief it should open empty with UNKNOWN_MAGIC when the file is not a clocks file.
TEST_F(ClocksTest, NotAClocksFile) {
    {
        std::ofstream out(this->path, std::ios::binary);
        out << std::string(64, 'x');
    }
    const auto [clocks, err] = Clocks::open(this->path, "cluster");
    ASSERT_MATCHES(err, journal::UNKNOWN_MAGIC);
    ASSERT_TRUE(clocks->get({1}).empty());
}

/// @brief it should save again at the next set after a save failed, also when no
/// clock changed.
TEST_F(ClocksTest, RetriesAFailedSave) {
    const auto missing = this->dir / "missing";
    const auto clocks = ASSERT_NIL_P(Clocks::open(missing / CLOCKS_FILE, "cluster"));
    ASSERT_OCCURRED_AS(clocks->set({data_channel(2, 1)}), x::fs::FS_ERROR);
    std::filesystem::create_directories(missing);
    ASSERT_NIL(clocks->set({data_channel(2, 1)}));
    const auto reopened = ASSERT_NIL_P(Clocks::open(missing / CLOCKS_FILE, "cluster"));
    ASSERT_EQ(reopened->get({2}).at(2), 1);
}

/// @brief it should save when a damaged file was removed before the first save.
TEST_F(ClocksTest, DamagedFileRemovedBeforeSave) {
    this->write_record(CLOCK_TYPE, "short");
    const auto [clocks, err] = Clocks::open(this->path, "cluster");
    ASSERT_MATCHES(err, journal::CORRUPT);
    std::filesystem::remove(this->path);
    ASSERT_NIL(clocks->set({data_channel(2, 1)}));
    ASSERT_FALSE(std::filesystem::exists(Clocks::damaged_path(this->path)));
    ASSERT_NIL(clocks->set({data_channel(3, 1)}));
    const auto reopened = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
    ASSERT_EQ(reopened->get({2, 3}).size(), 2);
}

/// @brief it should return no clocks when the path is not a regular file.
TEST_F(ClocksTest, NotARegularFile) {
    std::filesystem::create_directories(this->path);
    ASSERT_OCCURRED_AS_P(Clocks::open(this->path, "cluster"), journal::BASE_ERROR);
}

/// @brief it should remove the temp file that a crash during a save left.
TEST_F(ClocksTest, RemovesTemps) {
    auto tmp = this->path;
    tmp += ".tmp";
    {
        std::ofstream out(tmp);
        out << "partial";
    }
    const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
    ASSERT_NIL(clocks->remove_temps());
    ASSERT_FALSE(std::filesystem::exists(tmp));
}

/// @brief it should give a channel the clock that an earlier bus on the same file
/// registered, before the Core gives the channel again.
TEST_F(ClocksTest, BusRestoresKeptClocks) {
    {
        const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
        Bus bus(clocks);
        bus.register_channels({index_channel(1), data_channel(2, 1)});
    }
    const auto clocks = ASSERT_NIL_P(Clocks::open(this->path, "cluster"));
    Bus bus(clocks);
    const auto sub = bus.subscribe({2, 5});
    bus.register_keys({2, 5});
    bus.restore_clocks({2, 5});
    x::telem::Frame fr(2);
    fr.emplace(2, x::telem::Series(1.0f));
    fr.emplace(5, x::telem::Series(2.0f));
    bus.publish(fr);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.series->at(0).clock, 1);
    ASSERT_EQ(received.series->at(1).clock, 0);
}

/// @brief it should stamp the clocks of registered channels when it cannot save
/// them.
TEST_F(ClocksTest, BusStampsWhenTheSaveFails) {
    const auto clocks = ASSERT_NIL_P(
        Clocks::open(this->dir / "missing" / CLOCKS_FILE, "cluster")
    );
    Bus bus(clocks);
    const auto sub = bus.subscribe({2});
    bus.register_channels({data_channel(2, 1)});
    x::telem::Frame fr(1);
    fr.emplace(2, x::telem::Series(1.0f));
    bus.publish(fr);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.series->at(0).clock, 1);
    ASSERT_EQ(clocks->get({2}).at(2), 1);
}

/// @brief it should leave the clocks as they are on a bus with no clocks.
TEST(BusClocksTest, NoClocks) {
    Bus bus;
    const auto sub = bus.subscribe({2});
    bus.register_keys({2});
    bus.restore_clocks({2});
    x::telem::Frame fr(1);
    fr.emplace(2, x::telem::Series(1.0f));
    bus.publish(fr);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.series->at(0).clock, 0);
}
}
