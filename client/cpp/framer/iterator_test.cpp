// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::framer {
namespace {
/// @brief returns the samples of every series of key in fr, in frame order.
template<typename T>
std::vector<T> values_of(const x::telem::Frame &fr, const channel::Key key) {
    std::vector<T> out;
    for (std::size_t i = 0; i < fr.size(); i++) {
        if (fr.channels->at(i) != key) continue;
        const auto vals = fr.series->at(i).values<T>();
        out.insert(out.end(), vals.begin(), vals.end());
    }
    return out;
}

/// @brief returns the stamps of every time of fr, in frame order.
std::vector<std::int64_t> times_of(const x::telem::Frame &fr) {
    std::vector<std::int64_t> out;
    if (fr.times == nullptr) return out;
    for (const auto &t: *fr.times) {
        const auto vals = t.series.values<std::int64_t>();
        out.insert(out.end(), vals.begin(), vals.end());
    }
    return out;
}

/// @brief returns the nanoseconds of each offset from start.
std::vector<std::int64_t>
stamps(const x::telem::Timestamp start, const std::vector<int> &offsets) {
    std::vector<std::int64_t> out;
    out.reserve(offsets.size());
    for (const auto offset: offsets)
        out.push_back((start + x::telem::SECOND * offset).nanoseconds());
    return out;
}

/// @brief writes one domain of samples at start plus each offset in seconds.
void write_domain(
    Synnax &client,
    const channel::Channel &data,
    const x::telem::Timestamp start,
    const std::vector<int> &offsets,
    const std::vector<float> &values
) {
    const auto first = start + x::telem::SECOND * offsets.front();
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(timed_writer_config({data.key}, first))
    );
    std::vector<x::telem::Timestamp> times;
    times.reserve(offsets.size());
    for (const auto offset: offsets)
        times.push_back(start + x::telem::SECOND * offset);
    auto fr = x::telem::Frame(1);
    fr.emplace_time(0, x::telem::Series(times));
    fr.emplace(data.key, x::telem::Series(values));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
}

class IteratorTest : public ::testing::Test {
protected:
    Synnax client = new_test_client();
    channel::Channel data;
    x::telem::Timestamp start = x::telem::Timestamp::now();

    void SetUp() override {
        this->data = create_stored_channel(this->client);
        write_domain(client, data, start, {1, 2, 3, 4, 5}, {1, 2, 3, 4, 5});
        write_domain(client, data, start, {10, 11, 12}, {10, 11, 12});
    }

    [[nodiscard]] IteratorConfig config(std::vector<channel::Key> keys) const {
        return IteratorConfig{
            .channels = std::move(keys),
            .bounds = x::telem::TimeRange(start, start + x::telem::SECOND * 20),
        };
    }
};
}

/// @brief it should read the samples and their time at a time inside the stored data
/// after a seek.
TEST_F(IteratorTest, SeekGEThenNextReadsFrame) {
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(config({data.key})));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start + x::telem::SECOND * 3)));
    ASSERT_FALSE(ASSERT_NIL_P(iter.valid()));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next(x::telem::SECOND * 2)));
    EXPECT_EQ(values_of<float>(iter.value, data.key), (std::vector<float>{3, 4}));
    EXPECT_EQ(times_of(iter.value), stamps(start, {3, 4}));
    ASSERT_TRUE(ASSERT_NIL_P(iter.valid()));
    ASSERT_NIL(iter.close());
}

/// @brief it should step forward and backward by a span.
TEST_F(IteratorTest, NextAndPrevStepBySpan) {
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(config({data.key})));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start + x::telem::SECOND)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next(x::telem::SECOND * 3)));
    EXPECT_EQ(values_of<float>(iter.value, data.key), (std::vector<float>{1, 2, 3}));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next(x::telem::SECOND * 3)));
    EXPECT_EQ(values_of<float>(iter.value, data.key), (std::vector<float>{4, 5}));
    ASSERT_TRUE(ASSERT_NIL_P(iter.prev(x::telem::SECOND * 3)));
    EXPECT_EQ(values_of<float>(iter.value, data.key), (std::vector<float>{1, 2, 3}));
    ASSERT_NIL(iter.close());
}

/// @brief it should step by the chunk size with the auto span, in both directions.
TEST_F(IteratorTest, NextAndPrevStepByAutoSpan) {
    auto cfg = config({data.key});
    cfg.chunk_size = 3;
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(cfg));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next()));
    EXPECT_EQ(values_of<float>(iter.value, data.key), (std::vector<float>{1, 2, 3}));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next()));
    EXPECT_EQ(values_of<float>(iter.value, data.key), (std::vector<float>{4, 5, 10}));
    ASSERT_TRUE(ASSERT_NIL_P(iter.prev()));
    EXPECT_EQ(values_of<float>(iter.value, data.key), (std::vector<float>{1, 2, 3}));
    ASSERT_NIL(iter.close());
}

/// @brief it should read the data on each side of a gap with the auto span.
TEST_F(IteratorTest, SeekIntoGapThenStepByAutoSpan) {
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(config({data.key})));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_le(start + x::telem::SECOND * 7)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.prev()));
    EXPECT_EQ(
        values_of<float>(iter.value, data.key),
        (std::vector<float>{1, 2, 3, 4, 5})
    );
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start + x::telem::SECOND * 7)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next()));
    EXPECT_EQ(values_of<float>(iter.value, data.key), (std::vector<float>{10, 11, 12}));
    ASSERT_FALSE(ASSERT_NIL_P(iter.next()));
    EXPECT_TRUE(iter.value.empty());
    ASSERT_NIL(iter.close());
}

/// @brief it should report false for a seek that finds no stored data.
TEST_F(IteratorTest, SeekWithNoData) {
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(config({data.key})));
    ASSERT_FALSE(ASSERT_NIL_P(iter.seek_ge(start + x::telem::SECOND * 15)));
    ASSERT_FALSE(ASSERT_NIL_P(iter.next()));
    ASSERT_FALSE(ASSERT_NIL_P(iter.valid()));
    ASSERT_FALSE(ASSERT_NIL_P(iter.seek_le(start)));
    ASSERT_NIL(iter.close());
}

/// @brief it should find the stored times on each side of a time inside a domain.
TEST_F(IteratorTest, RangeAroundTime) {
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(config({data.key})));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_le(start + x::telem::SECOND * 11)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.prev()));
    EXPECT_EQ(times_of(iter.value), stamps(start, {1, 2, 3, 4, 5, 10}));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start + x::telem::SECOND * 11)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next()));
    EXPECT_EQ(times_of(iter.value), stamps(start, {11, 12}));
    ASSERT_NIL(iter.close());
}

/// @brief it should return NOT_FOUND when opening an iterator on a missing channel.
TEST_F(IteratorTest, OpenOnMissingChannel) {
    ASSERT_OCCURRED_AS_P(
        client.telem.open_iterator(config({data.key, 1000})),
        x::errors::NOT_FOUND
    );
}

/// @brief it should ask for each channel in the unit that the config names.
TEST_F(IteratorTest, OpenWithUnits) {
    auto cfg = config({data.key});
    cfg.units = {{data.key, {.key = 0}}};
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(cfg));
    ASSERT_NIL(iter.close());
    cfg.units = {{data.key, {.key = 7}}};
    ASSERT_OCCURRED_AS_P(client.telem.open_iterator(cfg), x::errors::VALIDATION);
}
}
