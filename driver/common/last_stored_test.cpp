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
    EXPECT_EQ(ASSERT_NIL_P(last_stored(client.telem, index.key)), std::nullopt);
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
    EXPECT_EQ(ASSERT_NIL_P(last_stored(client.telem, index.key)), at(102));
}

/// @brief it should return the Core's error for a channel that does not exist.
TEST(LastStored, ReturnsErrorForMissingChannel) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(last_stored(client.telem, 1), x::errors::NOT_FOUND);
}

/// @brief it should return x::errors::CANCELLED after a cancel.
TEST(LastStored, ReturnsCancelledAfterCancel) {
    auto client = new_test_client();
    const auto [index, _] = create_indexed_pair(client);
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(
        last_stored(client.telem, index.key, canceler),
        x::errors::CANCELLED
    );
}

/// @brief it should read the last 17 samples of a channel and the stamps of its index,
/// from the last of several writes.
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
    const auto fr = ASSERT_NIL_P(last_samples(client.telem, data.key, at(1000)));
    std::vector<float> values;
    std::vector<x::telem::Timestamp> stamps;
    for (const auto &[key, series]: fr) {
        EXPECT_EQ(key, data.key);
        for (const auto v: series.values<float>())
            values.push_back(v);
    }
    ASSERT_NE(fr.times, nullptr);
    for (const auto &[group, time]: *fr.times) {
        EXPECT_EQ(time.clock, index.key);
        for (const auto t: time.values<std::int64_t>())
            stamps.emplace_back(t);
    }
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
    const auto read = ASSERT_NIL_P(last_samples(client.telem, data.key, at(12)));
    std::vector<float> values;
    for (const auto &[key, series]: read)
        if (key == data.key)
            for (const auto v: series.values<float>())
                values.push_back(v);
    EXPECT_EQ(values, (std::vector<float>{1, 2}));
}

/// @brief it should read the last samples of a channel with no index and their stamps,
/// on the clock that storage picked for them.
TEST(LastSamples, ReadsAChannelWithNoIndexAndItsStamps) {
    auto client = new_test_client();
    synnax::channel::Channel data{
        .name = make_unique_channel_name("no_index"),
        .data_type = x::telem::FLOAT32_T,
    };
    ASSERT_NIL(client.channels.create(data));
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    auto cfg = absolute_writer_config({data.key}, at(10));
    cfg.time_groups = {{data.key}};
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    x::telem::Frame fr(1);
    fr.emplace(data.key, x::telem::Series(std::vector<float>{1, 2, 3}));
    fr.emplace_time(0, x::telem::Series(std::vector{at(10), at(11), at(12)}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    const auto read = ASSERT_NIL_P(last_samples(client.telem, data.key, at(12)));
    ASSERT_EQ(read.size(), 1);
    EXPECT_EQ(read.channels->at(0), data.key);
    EXPECT_EQ(read.series->at(0).values<float>(), (std::vector<float>{1, 2}));
    ASSERT_NE(read.times, nullptr);
    ASSERT_EQ(read.times->size(), 1);
    const auto &time = read.times->at(0).series;
    EXPECT_NE(time.clock, 0);
    EXPECT_EQ(time.clock, read.series->at(0).clock);
    EXPECT_EQ(
        time.values<std::int64_t>(),
        (std::vector{at(10).nanoseconds(), at(11).nanoseconds()})
    );
}

/// @brief it should read the last stamps of an index channel, on its own clock.
TEST(LastSamples, ReadsAnIndexChannel) {
    auto client = new_test_client();
    const auto [index, data] = create_indexed_pair(client);
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config({index.key}, at(10)))
    );
    x::telem::Frame fr(1);
    fr.emplace(index.key, x::telem::Series(std::vector{at(10), at(11), at(12)}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    const auto read = ASSERT_NIL_P(last_samples(client.telem, index.key, at(12)));
    ASSERT_EQ(read.size(), 1);
    EXPECT_EQ(read.channels->at(0), index.key);
    EXPECT_EQ(read.series->at(0).clock, index.key);
    EXPECT_EQ(
        read.series->at(0).values<std::int64_t>(),
        (std::vector{at(10).nanoseconds(), at(11).nanoseconds()})
    );
}

/// @brief it should read nothing from a channel with no data.
TEST(LastSamples, ReadsNothingFromAnEmptyChannel) {
    auto client = new_test_client();
    const auto [index, data] = create_indexed_pair(client);
    const auto fr = ASSERT_NIL_P(
        last_samples(client.telem, data.key, x::telem::Timestamp::now())
    );
    EXPECT_TRUE(fr.empty());
}
}
