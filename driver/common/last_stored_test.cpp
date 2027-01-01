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
#include <string>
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
/// @brief it should return nothing for a channel with no data.
TEST(LastStored, ReturnsNothingForEmptyChannel) {
    auto client = new_test_client();
    const auto ch = create_stored_channel(client);
    EXPECT_EQ(ASSERT_NIL_P(last_stored(client.telem, {ch.key})), std::nullopt);
}

/// @brief it should return the last timestamp of the last of several writes.
TEST(LastStored, ReturnsLastTimestamp) {
    auto client = new_test_client();
    const auto data = create_stored_channel(client);
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    for (const int start: {100, 10}) {
        auto writer = ASSERT_NIL_P(
            client.telem.open_writer(timed_writer_config({data.key}, at(start)))
        );
        x::telem::Frame fr(1);
        fr.emplace_time(
            0,
            x::telem::Series(std::vector{at(start), at(start + 1), at(start + 2)})
        );
        fr.emplace(data.key, x::telem::Series(std::vector<float>{1, 2, 3}));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    }
    EXPECT_EQ(ASSERT_NIL_P(last_stored(client.telem, {data.key})), at(102));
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

/// @brief it should return the time of the last sample of the channel itself when
/// another channel of its time group goes on without it.
TEST(LastStored, ReturnsLastTimeOfChannelThatItsGroupOutlives) {
    auto client = new_test_client();
    const auto at = [](const int seconds) {
        return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
    };
    const auto ends = create_stored_channel(client, x::telem::FLOAT32_T);
    const auto goes_on = create_stored_channel(client, x::telem::FLOAT32_T);
    const auto write = [&](const std::vector<synnax::channel::Key> &group,
                           const int start) {
        auto cfg = absolute_writer_config(group, at(start));
        cfg.time_groups = {group};
        auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
        x::telem::Frame fr(group.size());
        for (const auto key: group)
            fr.emplace(key, x::telem::Series(std::vector<float>{1, 2}));
        fr.emplace_time(0, x::telem::Series(std::vector{at(start), at(start + 1)}));
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    };
    write({ends.key, goes_on.key}, 100);
    write({goes_on.key}, 200);
    EXPECT_EQ(ASSERT_NIL_P(last_stored(client.telem, {ends.key})), at(101));
    EXPECT_EQ(ASSERT_NIL_P(last_stored(client.telem, {goes_on.key})), at(201));
}

/// @brief it should return the Core's error for a channel that does not exist.
TEST(LastStored, ReturnsErrorForMissingChannel) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(last_stored(client.telem, {1}), x::errors::NOT_FOUND);
}

/// @brief it should return x::errors::CANCELLED after a cancel.
TEST(LastStored, ReturnsCancelledAfterCancel) {
    auto client = new_test_client();
    const auto ch = create_stored_channel(client);
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(
        last_stored(client.telem, {ch.key}, canceler),
        x::errors::CANCELLED
    );
}

namespace {
/// @brief a stored sample and its stamp.
template<typename T>
using Stamped = std::pair<x::telem::Timestamp, T>;

x::telem::Timestamp at(const int seconds) {
    return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
}

/// @brief returns the samples of channel in frame with the stamps that stamps_of gives.
template<typename T>
std::vector<Stamped<T>>
stamped(const x::telem::Frame &frame, const synnax::channel::Key channel) {
    std::vector<Stamped<T>> out;
    for (const auto &[key, series]: frame) {
        EXPECT_EQ(key, channel);
        const auto stamps = stamps_of(frame, channel, series);
        if (!stamps.has_value()) {
            ADD_FAILURE() << "no stamps";
            continue;
        }
        for (size_t i = 0; i < series.size(); i++)
            out.emplace_back(
                stamps->template at<x::telem::Timestamp>(static_cast<int>(i)),
                series.template at<T>(static_cast<int>(i))
            );
    }
    return out;
}

/// @brief writes values of channel at stamps.
template<typename T>
void store(
    synnax::Synnax &client,
    const synnax::channel::Key channel,
    const std::vector<x::telem::Timestamp> &stamps,
    const std::vector<T> &values
) {
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(timed_writer_config({channel}, stamps.front()))
    );
    x::telem::Frame fr(1);
    fr.emplace(channel, x::telem::Series(values));
    fr.emplace_time(0, x::telem::Series(stamps));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
}
}

/// @brief it should read the newest sample at or before the stamp and each later one,
/// over several writes, one of them stamped in the future.
TEST(SamplesFrom, ReadsTheSampleBeforeAStampAndEachLaterOne) {
    auto client = new_test_client();
    const auto data = create_stored_channel(client, x::telem::STRING_T);
    const auto ahead = x::telem::Timestamp::now() + x::telem::HOUR;
    store<std::string>(client, data.key, {at(10), at(11)}, {"a", "bb"});
    store<std::string>(client, data.key, {at(20), ahead}, {"c", "future"});
    const auto read = [&](const x::telem::Timestamp from) {
        return stamped<std::string>(
            ASSERT_NIL_P(
                samples_from(client.telem, data.key, x::telem::STRING_T, from)
            ),
            data.key
        );
    };
    using Want = std::vector<Stamped<std::string>>;
    EXPECT_EQ(read(at(15)), (Want{{at(11), "bb"}, {at(20), "c"}, {ahead, "future"}}));
    EXPECT_EQ(read(at(20)), (Want{{at(20), "c"}, {ahead, "future"}}));
    EXPECT_EQ(read(ahead), (Want{{ahead, "future"}}));
    EXPECT_EQ(
        read(at(1)),
        (Want{{at(10), "a"}, {at(11), "bb"}, {at(20), "c"}, {ahead, "future"}})
    );
}

/// @brief it should ask for the samples in the unit that the caller names.
TEST(SamplesFrom, ReadsInTheNamedUnit) {
    auto client = new_test_client();
    const auto data = create_stored_channel(client, x::telem::FLOAT32_T);
    store<float>(client, data.key, {at(10)}, {5});
    const auto read = [&](const synnax::channel::UnitKey unit) {
        return samples_from(
            client.telem,
            data.key,
            x::telem::FLOAT32_T,
            at(10),
            x::telem::TIMESTAMP_MAX,
            1,
            {{data.key, {.key = unit}}}
        );
    };
    EXPECT_EQ(
        stamped<float>(ASSERT_NIL_P(read(0)), data.key),
        (std::vector<Stamped<float>>{{at(10), 5}})
    );
    ASSERT_OCCURRED_AS_P(read(7), x::errors::VALIDATION);
}

/// @brief it should read back over more samples than one step of the read holds, and
/// stop once it reached the stamp.
TEST(SamplesFrom, ReadsBackOverManySteps) {
    auto client = new_test_client();
    const auto data = create_stored_channel(client);
    std::vector<x::telem::Timestamp> stamps;
    std::vector<float> values;
    for (int i = 0; i < 3000; i++) {
        stamps.push_back(at(1000 + i));
        values.push_back(static_cast<float>(i));
    }
    store(client, data.key, stamps, values);
    const auto got = stamped<float>(
        ASSERT_NIL_P(
            samples_from(client.telem, data.key, x::telem::FLOAT32_T, at(2500))
        ),
        data.key
    );
    ASSERT_GE(got.size(), 1500U);
    ASSERT_LT(got.size(), 3000U);
    ASSERT_LE(got.front().first, at(2500));
    for (size_t i = 0; i < got.size(); i++) {
        const auto k = stamps.size() - got.size() + i;
        ASSERT_EQ(got[i], (Stamped<float>{stamps[k], values[k]}));
    }
}

/// @brief it should stop at the limit when the stamp lies further back than that.
TEST(SamplesFrom, StopsAtTheLimitForAStampFarBehind) {
    constexpr size_t stored = 70000;
    auto client = new_test_client();
    const auto data = create_stored_channel(client);
    std::vector<x::telem::Timestamp> stamps;
    std::vector<float> values;
    for (size_t i = 0; i < stored; i++) {
        stamps.push_back(at(1000) + x::telem::MILLISECOND * static_cast<int>(i));
        values.push_back(static_cast<float>(i));
    }
    store(client, data.key, stamps, values);
    const auto got = stamped<float>(
        ASSERT_NIL_P(
            samples_from(client.telem, data.key, x::telem::FLOAT32_T, at(1000))
        ),
        data.key
    );
    ASSERT_GE(got.size(), MOST_SAMPLES);
    ASSERT_LT(got.size(), MOST_SAMPLES + 1024);
    EXPECT_EQ(got.front().first, stamps[stored - got.size()]);
    EXPECT_EQ(got.back(), (Stamped<float>{stamps.back(), values.back()}));
    // A read that ends before the later samples reaches the stamp.
    const auto bounded = stamped<float>(
        ASSERT_NIL_P(samples_from(
            client.telem,
            data.key,
            x::telem::FLOAT32_T,
            stamps[0],
            stamps[2]
        )),
        data.key
    );
    EXPECT_EQ(
        bounded,
        (std::vector<Stamped<float>>{{stamps[0], values[0]}, {stamps[1], values[1]}})
    );
}

/// @brief it should stop at the limit of bytes when the samples are long.
TEST(SamplesFrom, StopsAtTheLimitOfBytes) {
    constexpr size_t stored = 70;
    constexpr size_t length = 1 << 20;
    auto client = new_test_client();
    const auto data = create_stored_channel(client, x::telem::STRING_T);
    for (size_t i = 0; i < stored; i++)
        store<std::string>(
            client,
            data.key,
            {at(static_cast<int>(1000 + i))},
            {std::string(length, 'x')}
        );
    const auto got = stamped<std::string>(
        ASSERT_NIL_P(
            samples_from(client.telem, data.key, x::telem::STRING_T, at(1000))
        ),
        data.key
    );
    ASSERT_GE(got.size() * length, MOST_SAMPLE_BYTES - length);
    ASSERT_LE(got.size() * length, MOST_SAMPLE_BYTES + length);
    EXPECT_EQ(got.back().first, at(1000 + stored - 1));
}

/// @brief it should give each sample of a channel the stamp of the clock that timed it,
/// when the channel moved between clocks.
TEST(SamplesFrom, ReadsAChannelAcrossAMoveBetweenClocks) {
    auto client = new_test_client();
    const auto moving = create_stored_channel(client).key;
    const auto staying = create_stored_channel(client).key;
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
    const auto got = stamped<float>(
        ASSERT_NIL_P(samples_from(client.telem, moving, x::telem::FLOAT32_T, at(15))),
        moving
    );
    std::vector<Stamped<float>> want;
    for (const int first: {10, 30})
        for (int s = first; s < first + 10; s++)
            want.emplace_back(at(s), static_cast<float>(s));
    EXPECT_EQ(got, want);
}

/// @brief it should read nothing from a channel with no data.
TEST(SamplesFrom, ReadsNothingFromAnEmptyChannel) {
    auto client = new_test_client();
    const auto data = create_stored_channel(client);
    EXPECT_TRUE(
        ASSERT_NIL_P(samples_from(client.telem, data.key, x::telem::FLOAT32_T, at(100)))
            .empty()
    );
}

/// @brief it should return the error of a channel that does not exist.
TEST(SamplesFrom, ReturnsErrorForMissingChannel) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        samples_from(client.telem, 1, x::telem::FLOAT32_T, at(100)),
        x::errors::NOT_FOUND
    );
}

/// @brief it should give the last of several samples with one stamp, for a type of a
/// fixed and of a variable density, when the stamp is not after the given one.
TEST(LastBefore, GivesTheLastSampleOfOneStamp) {
    constexpr synnax::channel::Key channel = 5;
    constexpr synnax::channel::Key clock = 7;
    const auto frame_of = [&](x::telem::Series data) {
        x::telem::Series time(std::vector{at(10), at(11), at(11)});
        for (auto *s: {&data, &time}) {
            s->alignment = x::telem::Alignment(3, 4);
            s->clock = clock;
        }
        x::telem::Frame frame(channel, std::move(data));
        frame.times = std::make_unique<std::vector<x::telem::GroupTime>>();
        frame.times->push_back({.series = std::move(time)});
        return frame;
    };
    const auto numbers = frame_of(x::telem::Series(std::vector<float>{1, 2, 3}));
    EXPECT_FALSE(last_before(numbers, channel, at(10)).has_value());
    const auto number = last_before(numbers, channel, at(11));
    ASSERT_TRUE(number.has_value());
    EXPECT_EQ(
        stamped<float>(number.value(), channel),
        (std::vector<Stamped<float>>{{at(11), 3}})
    );
    const auto text = last_before(
        frame_of(x::telem::Series(std::vector<std::string>{"a", "bb", "ccc"})),
        channel,
        at(12)
    );
    ASSERT_TRUE(text.has_value());
    EXPECT_EQ(
        stamped<std::string>(text.value(), channel),
        (std::vector<Stamped<std::string>>{{at(11), "ccc"}})
    );
    EXPECT_FALSE(last_before(x::telem::Frame(), channel, at(12)).has_value());
}

/// @brief it should give the last sample of a series that is its own clock, with its
/// own stamp.
TEST(LastBefore, GivesTheLastSampleOfASeriesThatIsItsOwnClock) {
    constexpr synnax::channel::Key channel = 5;
    x::telem::Series series(std::vector{at(10), at(11)});
    series.clock = channel;
    const x::telem::Frame frame(channel, std::move(series));
    EXPECT_FALSE(last_before(frame, channel, at(10)).has_value());
    const auto last = last_before(frame, channel, at(11));
    ASSERT_TRUE(last.has_value());
    EXPECT_EQ(
        stamped<x::telem::Timestamp>(last.value(), channel),
        (std::vector<Stamped<x::telem::Timestamp>>{{at(11), at(11)}})
    );
}

/// @brief it should give no stamps for a series whose clock the frame holds no time
/// for.
TEST(StampsOf, ReturnsNothingWithoutATime) {
    x::telem::Series series(std::vector<float>{1, 2});
    series.clock = 7;
    const x::telem::Frame frame;
    EXPECT_FALSE(stamps_of(frame, 5, series).has_value());
}

/// @brief it should give the samples of a series that is its own clock as their own
/// stamps, when the frame holds no time.
TEST(StampsOf, ReturnsASeriesThatIsItsOwnClock) {
    constexpr synnax::channel::Key channel = 5;
    x::telem::Series series(std::vector{at(10), at(11)});
    series.clock = channel;
    series.alignment = x::telem::Alignment(3, 4);
    const x::telem::Frame frame;
    const auto stamps = stamps_of(frame, channel, series);
    ASSERT_TRUE(stamps.has_value());
    EXPECT_EQ(
        stamps.value().values<std::int64_t>(),
        (std::vector{at(10).nanoseconds(), at(11).nanoseconds()})
    );
    EXPECT_EQ(stamps.value().alignment, series.alignment);
    EXPECT_EQ(stamps.value().clock, channel);
    EXPECT_FALSE(stamps_of(frame, 6, series).has_value());
}
}
