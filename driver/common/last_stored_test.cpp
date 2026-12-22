// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <memory>
#include <optional>
#include <set>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/last_stored.h"

namespace driver::common {
/// @brief it should return nothing for an index channel with no data.
TEST(LastStored, ReturnsNothingForEmptyChannel) {
    auto client = new_test_client();
    const auto [index, _] = create_indexed_pair(client);
    EXPECT_EQ(ASSERT_NIL_P(last_stored(client.telem, {index.key})), std::nullopt);
}

/// @brief it should return the last timestamp of the last of several writes.
TEST(LastStored, ReturnsLastTimestamp) {
    auto client = new_test_client();
    const auto [index, data] = create_indexed_pair(client);
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    for (const int start: {100, 10}) {
        auto writer = ASSERT_NIL_P(client.telem.open_writer(
            absolute_writer_config({index.key, data.key}, at(start))
        ));
        x::telem::Frame fr(2);
        fr.emplace(
            index.key,
            x::telem::Series(std::vector{at(start), at(start + 1), at(start + 2)})
        );
        fr.emplace(data.key, x::telem::Series(std::vector<float>{1, 2, 3}));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    }
    EXPECT_EQ(ASSERT_NIL_P(last_stored(client.telem, {index.key})), at(102));
}

/// @brief it should return the time of the last sample of a channel with no index.
TEST(LastStored, ReturnsLastTimeOfChannelWithNoIndex) {
    auto client = new_test_client();
    const auto ch = create_stored_channel(client, x::telem::FLOAT32_T);
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    auto cfg = absolute_writer_config({ch.key}, at(100));
    cfg.time_groups = {{ch.key}};
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    x::telem::Frame fr(1);
    fr.emplace(ch.key, x::telem::Series(std::vector<float>{1, 2, 3}));
    fr.emplace_time(0, x::telem::Series(std::vector{at(100), at(101), at(102)}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    EXPECT_EQ(ASSERT_NIL_P(last_stored(client.telem, {ch.key})), at(102));
}

/// @brief it should return the newest time stored in any of several channels, in either
/// order.
TEST(LastStored, ReturnsNewestTimeOfSeveralChannels) {
    auto client = new_test_client();
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    const auto older = create_stored_channel(client, x::telem::FLOAT32_T);
    const auto newer = create_stored_channel(client, x::telem::FLOAT32_T);
    const auto empty = create_stored_channel(client, x::telem::FLOAT32_T);
    for (const auto &[key, last]:
         {std::pair{older.key, 100}, std::pair{newer.key, 105}}) {
        auto cfg = absolute_writer_config({key}, at(last));
        cfg.time_groups = {{key}};
        auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
        x::telem::Frame fr(1);
        fr.emplace(key, x::telem::Series(std::vector<float>{1}));
        fr.emplace_time(0, x::telem::Series(std::vector{at(last)}));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    }
    EXPECT_EQ(
        ASSERT_NIL_P(last_stored(client.telem, {older.key, newer.key, empty.key})),
        at(105)
    );
    EXPECT_EQ(
        ASSERT_NIL_P(last_stored(client.telem, {empty.key, newer.key, older.key})),
        at(105)
    );
}

/// @brief it should return the Core's error for a channel that does not exist.
TEST(LastStored, ReturnsErrorForMissingChannel) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(last_stored(client.telem, {1}), x::errors::NOT_FOUND);
}

/// @brief it should return x::errors::CANCELLED after a cancel.
TEST(LastStored, ReturnsCancelledAfterCancel) {
    auto client = new_test_client();
    const auto [index, _] = create_indexed_pair(client);
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(
        last_stored(client.telem, {index.key}, canceler),
        x::errors::CANCELLED
    );
}

/// @brief the samples of a channel in a frame, the stamp of each under the clock of its
/// series, and the clocks.
struct Samples {
    std::vector<float> values;
    std::vector<x::telem::Timestamp> stamps;
    std::set<std::uint32_t> clocks;
};

/// @brief returns the samples of key in fr, a read that holds their times.
Samples samples_of(const x::telem::Frame &fr, const synnax::channel::Key key) {
    Samples out;
    for (const auto &[k, series]: fr) {
        if (k != key) continue;
        out.clocks.insert(series.clock);
        for (const auto v: series.values<float>())
            out.values.push_back(v);
        if (fr.times == nullptr) continue;
        for (const auto &t: *fr.times)
            if (t.series.clock == series.clock &&
                t.series.alignment == series.alignment)
                for (const auto s: t.series.values<std::int64_t>())
                    out.stamps.emplace_back(s);
    }
    return out;
}

/// @brief it should read the last 17 samples of a channel and their stamps, from the
/// last of several writes.
TEST(LastSamples, ReadsTheLast17SamplesAndTheirStamps) {
    auto client = new_test_client();
    const auto [index, data] = create_indexed_pair(client);
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    for (const int start: {100, 10}) {
        auto writer = ASSERT_NIL_P(client.telem.open_writer(
            absolute_writer_config({index.key, data.key}, at(start))
        ));
        std::vector<x::telem::Timestamp> stamps;
        std::vector<float> values;
        for (int i = 0; i < 30; i++) {
            stamps.push_back(at(start + i));
            values.push_back(static_cast<float>(start + i));
        }
        x::telem::Frame fr(2);
        fr.emplace(index.key, x::telem::Series(stamps));
        fr.emplace(data.key, x::telem::Series(values));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    }
    const auto fr = ASSERT_NIL_P(last_samples(client.telem, {data.key}, at(1000)));
    const auto [values, stamps, clocks] = samples_of(fr, data.key);
    EXPECT_EQ(clocks, std::set{index.key});
    std::vector<float> want_values;
    std::vector<x::telem::Timestamp> want_stamps;
    for (int s = 113; s < 130; s++) {
        want_values.push_back(static_cast<float>(s));
        want_stamps.push_back(at(s));
    }
    EXPECT_EQ(values, want_values);
    EXPECT_EQ(stamps, want_stamps);
}

/// @brief it should read only the samples before end.
TEST(LastSamples, ReadsOnlyBeforeEnd) {
    auto client = new_test_client();
    const auto [index, data] = create_indexed_pair(client);
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config({index.key, data.key}, at(10)))
    );
    x::telem::Frame fr(2);
    fr.emplace(index.key, x::telem::Series(std::vector{at(10), at(11), at(12)}));
    fr.emplace(data.key, x::telem::Series(std::vector<float>{1, 2, 3}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    const auto read = ASSERT_NIL_P(last_samples(client.telem, {data.key}, at(12)));
    EXPECT_EQ(samples_of(read, data.key).values, (std::vector<float>{1, 2}));
}

/// @brief it should read the last 17 samples of a channel with no index, and the stamps
/// of each under the clock that timed it, when the channel moved between clocks inside
/// them.
TEST(LastSamples, ReadsAChannelWithNoIndexAcrossAMoveBetweenClocks) {
    auto client = new_test_client();
    std::vector<synnax::channel::Key> keys;
    for (const auto *name: {"moving", "staying"}) {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name(name),
            .data_type = x::telem::FLOAT32_T,
            .index = 0,
        };
        ASSERT_NIL(client.channels.create(ch));
        keys.push_back(ch.key);
    }
    const auto [moving, staying] = std::pair{keys[0], keys[1]};
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    // write writes n samples to each channel of one group from start, one a second.
    const auto write = [&](const std::vector<synnax::channel::Key> &group,
                           const int start,
                           const int n) {
        auto cfg = absolute_writer_config(group, at(start));
        cfg.time_groups = {group};
        auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
        std::vector<x::telem::Timestamp> stamps;
        std::vector<float> values;
        for (int i = 0; i < n; i++) {
            stamps.push_back(at(start + i));
            values.push_back(static_cast<float>(start + i));
        }
        x::telem::Frame fr(group.size());
        for (const auto key: group)
            fr.emplace(key, x::telem::Series(values));
        fr.emplace_time(0, x::telem::Series(stamps));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    };
    // The other channel goes on past the next start of the moving one, so the clock of
    // both cannot go on with the moving one.
    write({moving, staying}, 10, 10);
    write({staying}, 20, 40);
    write({moving}, 30, 10);
    const auto fr = ASSERT_NIL_P(last_samples(client.telem, {moving}, at(1000)));
    const auto [values, stamps, clocks] = samples_of(fr, moving);
    std::vector<float> want_values;
    std::vector<x::telem::Timestamp> want_stamps;
    for (const auto s:
         {13, 14, 15, 16, 17, 18, 19, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39}) {
        want_values.push_back(static_cast<float>(s));
        want_stamps.push_back(at(s));
    }
    EXPECT_EQ(values, want_values);
    EXPECT_EQ(stamps, want_stamps);
    EXPECT_EQ(clocks.size(), 2U);
}

/// @brief it should read nothing from a channel with no data.
TEST(LastSamples, ReadsNothingFromAnEmptyChannel) {
    auto client = new_test_client();
    const auto [index, data] = create_indexed_pair(client);
    const auto fr = ASSERT_NIL_P(
        last_samples(client.telem, {data.key}, x::telem::Timestamp::now())
    );
    EXPECT_TRUE(fr.empty());
}
}
