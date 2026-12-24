// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <future>
#include <map>
#include <memory>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::framer {
void test_downsample(
    const std::vector<int> &raw_data,
    std::vector<int> expected,
    std::uint32_t downsample_factor
);

/// @brief writes the frame until the streamer reads one. The Core does not acknowledge
/// an updated key set, so a write can reach the relay before the update does and be
/// dropped. Closes the send side to unblock the read once the deadline expires.
std::pair<x::telem::Frame, x::errors::Error>
read_while_writing(Streamer &streamer, Writer &writer, const x::telem::Frame &frame) {
    auto read = std::async(std::launch::async, [&] { return streamer.read(); });
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(10);
    while (read.wait_for(std::chrono::milliseconds(10)) != std::future_status::ready) {
        if (auto err = writer.write(frame)) {
            streamer.close_send();
            read.wait();
            return {x::telem::Frame(), err};
        }
        if (std::chrono::steady_clock::now() > deadline) {
            streamer.close_send();
            break;
        }
    }
    return read.get();
}

/// @brief it should correctly receive a frame of streamed telemetry from the DB.
TEST(StreamerTests, testStreamBasic) {
    auto client = new_test_client();
    auto data = create_virtual_channel(client);
    auto now = x::telem::Timestamp::now();

    auto streamer = ASSERT_NIL_P(client.telem.open_streamer(
        synnax::framer::StreamerConfig{
            {data.key},
        }
    ));
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config({data.key}, now))
    );

    auto frame = x::telem::Frame(1);
    float v = 1.0;
    frame.emplace(data.key, x::telem::Series(v));
    ASSERT_NIL(writer.write(frame));
    ASSERT_NIL_P(writer.commit());
    auto res_frame = ASSERT_NIL_P(streamer.read());
    ASSERT_EQ(res_frame.size(), 1);
    ASSERT_EQ(res_frame.series->at(0).at<float>(0), v);

    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should give the samples of a calculation the time of its input.
TEST(StreamerTests, CalculationHasTheTimeOfItsInput) {
    auto client = new_test_client();
    const auto data = create_stored_channel(client);
    const auto calc = ASSERT_NIL_P(create_calculated_channel(
        client,
        make_unique_channel_name("calc"),
        "return " + data.name + " * 2"
    ));
    auto streamer = ASSERT_NIL_P(
        client.telem.open_streamer(synnax::framer::StreamerConfig{{data.key, calc.key}})
    );
    const auto now = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(timed_writer_config({data.key}, now))
    );
    // The calculation subscribes to its input in the background. Each write brings a
    // frame of the stored data, so no read waits forever.
    int calculated = 0;
    for (int i = 0; i < 500 && calculated < 3; i++) {
        auto frame = x::telem::Frame(1);
        frame.emplace_time(0, x::telem::Series(now + x::telem::SECOND * i));
        frame.emplace(data.key, x::telem::Series(static_cast<float>(i)));
        ASSERT_NIL(writer.write(frame));
        const auto got = ASSERT_NIL_P(streamer.read());
        ASSERT_NE(got.times, nullptr);
        for (const auto &[key, series]: got) {
            const auto time = std::ranges::find_if(*got.times, [&](const auto &t) {
                return t.series.clock == series.clock;
            });
            ASSERT_NE(time, got.times->end());
            ASSERT_EQ(time->series.size(), series.size());
            const auto scale = key == calc.key ? 2 : 1;
            for (int j = 0; std::cmp_less(j, series.size()); j++) {
                const auto input = static_cast<int>(series.at<float>(j)) / scale;
                EXPECT_EQ(
                    time->series.at<std::int64_t>(j),
                    (now + x::telem::SECOND * input).nanoseconds()
                );
            }
            if (key == calc.key) calculated++;
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(10));
    }
    ASSERT_GE(calculated, 3);
    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should give each sample of two writers on the times of one source once and
/// with its time, when one writer is behind the other, so a time comes twice.
TEST(StreamerTests, GivesEachSampleItsTimeWhenATimeComesTwice) {
    auto client = new_test_client();
    const auto start = x::telem::Timestamp::now();
    const auto source = create_stored_channel(client);
    const auto ahead = create_stored_channel(client);
    const auto behind = create_stored_channel(client);
    // Each value is the number of seconds from start to its stamp.
    const std::vector<float> values{0, 1, 2, 3};
    std::vector<x::telem::Timestamp> stamps;
    stamps.reserve(values.size());
    for (const auto value: values)
        stamps.push_back(start + x::telem::SECOND * static_cast<std::int64_t>(value));
    auto stored = ASSERT_NIL_P(
        client.telem.open_writer(timed_writer_config({source.key}, start, "source"))
    );
    x::telem::Frame samples(source.key, x::telem::Series(values));
    samples.emplace_time(0, x::telem::Series(stamps));
    ASSERT_NIL(stored.write(samples));
    ASSERT_NIL_P(stored.commit());
    ASSERT_NIL(stored.close());
    auto streamer = ASSERT_NIL_P(client.telem.open_streamer(
        StreamerConfig{
            .channels = {ahead.key, behind.key},
        }
    ));
    const auto open = [&](const channel::Key key, const std::string &subject) {
        auto cfg = absolute_writer_config({key}, start, subject);
        cfg.time_of = source.key;
        return ASSERT_NIL_P(client.telem.open_writer(cfg));
    };
    auto first = open(ahead.key, "ahead"), second = open(behind.key, "behind");
    auto got = std::async(std::launch::async, [&] {
        std::map<channel::Key, std::vector<float>> given;
        for (size_t count = 0; count < 2 * values.size();) {
            const auto frame = ASSERT_NIL_P(streamer.read());
            if (frame.empty()) break;
            for (const auto &[key, series]: frame) {
                const auto at = series.alignment.uint64();
                const auto *time = [&]() -> const x::telem::Series * {
                    for (const auto &[_, t]: *frame.times)
                        if (const auto from = t.alignment.uint64();
                            t.clock == series.clock && from <= at &&
                            at + series.size() <= from + t.size())
                            return &t;
                    return nullptr;
                }();
                EXPECT_NE(time, nullptr) << "channel " << key << " at " << at;
                for (size_t i = 0; i < series.size(); i++) {
                    const auto value = series.at<float>(static_cast<int>(i));
                    given[key].push_back(value);
                    if (time == nullptr) continue;
                    const auto offset = at - time->alignment.uint64() + i;
                    EXPECT_EQ(
                        time->at<x::telem::Timestamp>(static_cast<int>(offset)),
                        stamps[static_cast<size_t>(value)]
                    );
                }
                count += series.size();
            }
        }
        return given;
    });
    x::telem::Frame all(ahead.key, x::telem::Series(values));
    all.emplace_time(0, x::telem::Series(stamps));
    ASSERT_NIL(first.write(all));
    for (size_t i = 0; i < values.size(); i++) {
        x::telem::Frame one(behind.key, x::telem::Series(values[i]));
        one.emplace_time(0, x::telem::Series(stamps[i]));
        ASSERT_NIL(second.write(one));
    }
    if (got.wait_for(std::chrono::seconds(10)) != std::future_status::ready)
        streamer.close_send();
    const auto given = got.get();
    EXPECT_EQ(
        given,
        (std::map<channel::Key, std::vector<float>>{
            {ahead.key, values},
            {behind.key, values},
        })
    );
    ASSERT_NIL(first.close());
    ASSERT_NIL(second.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should update streamer channels after construction.
TEST(StreamerTests, testStreamSetChannels) {
    auto client = new_test_client();
    auto data = create_virtual_channel(client);
    auto now = x::telem::Timestamp::now();

    auto streamer = ASSERT_NIL_P(
        client.telem.open_streamer(synnax::framer::StreamerConfig{})
    );

    ASSERT_NIL(streamer.set_channels({data.key}));

    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config({data.key}, now))
    );

    auto frame = x::telem::Frame(1);
    frame.emplace(
        data.key,
        x::telem::Series(
            std::vector<float>{1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.0, 10.0}
        )
    );

    auto res_frame = ASSERT_NIL_P(read_while_writing(streamer, writer, frame));

    ASSERT_EQ(res_frame.size(), 1);
    ASSERT_EQ(res_frame.series->at(0).values<float>()[0], 1.0);

    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should return NOT_FOUND from set_channels for a key that has no channel,
/// and keep streaming its previous channels.
TEST(StreamerTests, SetChannelsMissingKeyKeepsChannels) {
    auto client = new_test_client();
    auto data = create_virtual_channel(client);
    auto streamer = ASSERT_NIL_P(
        client.telem.open_streamer(synnax::framer::StreamerConfig{{data.key}})
    );
    ASSERT_OCCURRED_AS(streamer.set_channels({data.key, 1000}), x::errors::NOT_FOUND);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({data.key}, x::telem::Timestamp::now())
    ));
    const auto frame = x::telem::Frame(data.key, x::telem::Series(1.0f));
    auto res_frame = ASSERT_NIL_P(read_while_writing(streamer, writer, frame));
    ASSERT_EQ(res_frame.size(), 1);
    ASSERT_EQ(res_frame.series->at(0).values<float>()[0], 1.0);
    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should return NOT_FOUND from open_streamer for a key that has no channel.
TEST(StreamerTests, OpenMissingKey) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.telem.open_streamer(synnax::framer::StreamerConfig{{1000}}),
        x::errors::NOT_FOUND
    );
}

/// @brief it should read frames after setting the channels the streamer already has.
TEST(StreamerTests, StreamSetSameChannels) {
    auto client = new_test_client();
    auto data = create_virtual_channel(client);
    auto streamer = ASSERT_NIL_P(
        client.telem.open_streamer(synnax::framer::StreamerConfig{{data.key}})
    );
    ASSERT_NIL(streamer.set_channels({data.key}));
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({data.key}, x::telem::Timestamp::now())
    ));
    const auto frame = x::telem::Frame(data.key, x::telem::Series(1.0f));
    auto res_frame = ASSERT_NIL_P(read_while_writing(streamer, writer, frame));
    ASSERT_EQ(res_frame.size(), 1);
    ASSERT_EQ(res_frame.series->at(0).values<float>()[0], 1.0);
    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should read frames of the channels set after an empty set of channels.
TEST(StreamerTests, StreamSetChannelsAfterNone) {
    auto client = new_test_client();
    auto data = create_virtual_channel(client);
    auto streamer = ASSERT_NIL_P(
        client.telem.open_streamer(synnax::framer::StreamerConfig{{data.key}})
    );
    ASSERT_NIL(streamer.set_channels({}));
    ASSERT_NIL(streamer.set_channels({data.key}));
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({data.key}, x::telem::Timestamp::now())
    ));
    const auto frame = x::telem::Frame(data.key, x::telem::Series(1.0f));
    auto res_frame = ASSERT_NIL_P(read_while_writing(streamer, writer, frame));
    ASSERT_EQ(res_frame.size(), 1);
    ASSERT_EQ(res_frame.series->at(0).values<float>()[0], 1.0);
    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should correctly downsample streamed telemetry with various factors.
TEST(StreamerTests, TestStreamDownsample) {
    const std::vector data = {1, 2, 3, 4, 5, 6, 7, 8, 9, 10};

    test_downsample(data, data, 1);

    std::vector expected = {1, 3, 5, 7, 9};
    test_downsample(data, expected, 2);

    expected = {1, 4, 7, 10};
    test_downsample(data, expected, 3);

    expected = {1, 5, 9};
    test_downsample(data, expected, 4);

    expected = {1, 6};
    test_downsample(data, expected, 5);

    expected = {1, 7};
    test_downsample(data, expected, 6);

    expected = {1, 8};
    test_downsample(data, expected, 7);

    expected = {1, 9};
    test_downsample(data, expected, 8);

    expected = {1, 10};
    test_downsample(data, expected, 9);

    expected = {1};
    test_downsample(data, expected, 10);

    test_downsample(data, data, 0);
}

/// @brief it should correctly stream data from a variable density channel.
TEST(StreamerTests, TestStreamVariableChannel) {
    auto client = new_test_client();
    auto data = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("stream_variable_channel_data"),
        x::telem::STRING_T,
        true
    ));
    auto now = x::telem::Timestamp::now();
    std::vector channels = {data.key};
    auto streamer = ASSERT_NIL_P(client.telem.open_streamer(
        synnax::framer::StreamerConfig{
            .channels = {data.key},
        }
    ));

    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config(channels, now))
    );

    const std::string value = "cat";
    auto frame = x::telem::Frame(data.key, x::telem::Series(value));
    ASSERT_NIL(writer.write(frame));

    auto res_frame = ASSERT_NIL_P(streamer.read());
    ASSERT_EQ(res_frame.size(), 1);
    ASSERT_EQ(res_frame.series->at(0).at<std::string>(0), "cat");
    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

void test_downsample(
    const std::vector<int> &raw_data,
    std::vector<int> expected,
    std::uint32_t downsample_factor
) {
    auto client = new_test_client();
    auto data = create_virtual_channel(client, x::telem::INT32_T);
    auto now = x::telem::Timestamp::now();
    std::vector channels = {data.key};
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config(channels, now))
    );

    auto streamer = ASSERT_NIL_P(client.telem.open_streamer(
        synnax::framer::StreamerConfig{channels, downsample_factor}
    ));

    auto frame = x::telem::Frame(1);
    frame.emplace(data.key, x::telem::Series(raw_data));
    ASSERT_NIL(writer.write(frame));
    auto res_frame = ASSERT_NIL_P(streamer.read());

    for (size_t i = 0; i < expected.size(); i++)
        ASSERT_EQ(res_frame.series->at(0).values<int>()[i], expected[i]);
    ASSERT_EQ(
        res_frame.series->at(0).alignment_multiple,
        downsample_factor > 1 ? downsample_factor : 0
    );

    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief a streamer with exclude_groups should not receive frames from a writer
/// whose control subject has a matching group.
TEST(StreamerTests, testExcludeGroupsFiltersMatchingGroup) {
    auto client = new_test_client();
    auto data = create_virtual_channel(client);
    auto now = x::telem::Timestamp::now();
    std::vector channels = {data.key};

    auto streamer = ASSERT_NIL_P(client.telem.open_streamer(
        synnax::framer::StreamerConfig{
            .channels = channels,
            .exclude_groups = {42},
        }
    ));

    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = channels,
            .start = now,
            .authorities = {x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"grouped_writer", "gw-1", 42},
        }
    ));

    auto frame = x::telem::Frame(1);
    frame.emplace(data.key, x::telem::Series(static_cast<float>(1.0)));
    ASSERT_NIL(writer.write(frame));
    ASSERT_NIL_P(writer.commit());

    // Write from a different group to verify the streamer is still alive
    auto writer2 = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = channels,
            .start = now + 10 * x::telem::SECOND,
            .authorities = {x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"other_writer", "ow-1", 99},
        }
    ));

    auto frame2 = x::telem::Frame(1);
    frame2.emplace(data.key, x::telem::Series(static_cast<float>(2.0)));
    ASSERT_NIL(writer2.write(frame2));
    ASSERT_NIL_P(writer2.commit());

    auto res = ASSERT_NIL_P(streamer.read());
    ASSERT_EQ(res.size(), 1);
    ASSERT_EQ(res.series->at(0).at<float>(0), 2.0);

    ASSERT_NIL(writer.close());
    ASSERT_NIL(writer2.close());
    ASSERT_NIL(streamer.close());
}

/// @brief a streamer with exclude_groups should still receive frames from writers
/// with no group set.
TEST(StreamerTests, testExcludeGroupsPassesZeroGroup) {
    auto client = new_test_client();
    auto data = create_virtual_channel(client);
    auto now = x::telem::Timestamp::now();
    auto streamer = ASSERT_NIL_P(client.telem.open_streamer(
        synnax::framer::StreamerConfig{
            .channels = {data.key},
            .exclude_groups = {42},
        }
    ));

    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({data.key}, now, "ungrouped_writer")
    ));

    auto frame = x::telem::Frame(1);
    frame.emplace(data.key, x::telem::Series(static_cast<float>(7.0)));
    ASSERT_NIL(writer.write(frame));
    ASSERT_NIL_P(writer.commit());

    auto res = ASSERT_NIL_P(streamer.read());
    ASSERT_EQ(res.size(), 1);
    ASSERT_EQ(res.series->at(0).at<float>(0), 7.0);

    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

void test_downsample_string(
    const std::vector<std::string> &raw_data,
    const std::vector<std::string> &expected,
    std::uint32_t downsample_factor
) {
    auto client = new_test_client();

    auto virtual_channel = synnax::channel::Channel{
        .name = make_unique_channel_name("virtual_string_channel"),
        .data_type = x::telem::STRING_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client.channels.create(virtual_channel));

    auto now = x::telem::Timestamp::now();
    std::vector channels = {virtual_channel.key};
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config(channels, now))
    );

    auto streamer = ASSERT_NIL_P(client.telem.open_streamer(
        synnax::framer::StreamerConfig{channels, downsample_factor}
    ));

    auto frame = x::telem::Frame(
        virtual_channel.key,
        x::telem::Series(raw_data, x::telem::STRING_T)
    );
    ASSERT_NIL(writer.write(frame));
    auto res_frame = ASSERT_NIL_P(streamer.read());

    std::vector<std::string> received_strings = res_frame.series->at(0).strings();

    ASSERT_EQ(received_strings.size(), expected.size());
    for (size_t i = 0; i < expected.size(); i++)
        ASSERT_EQ(received_strings[i], expected[i]);

    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should correctly downsample string series data.
TEST(StreamerTests, TestStreamDownsampleString) {
    const std::vector<std::string> data =
        {"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"};
    const std::vector<std::string> expected = {"a", "c", "e", "g", "i"};
    test_downsample_string(data, expected, 2);
}

/// @brief it should fail the read of an open streamer with CANCELLED once its canceler
/// cancels.
TEST(StreamerTests, CancelsOpenStreamer) {
    auto client = new_test_client();
    const auto data = create_virtual_channel(client);
    const auto canceler = std::make_shared<freighter::Canceler>();
    auto streamer = ASSERT_NIL_P(
        client.telem.open_streamer(StreamerConfig{.channels = {data.key}}, canceler)
    );
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(streamer.read(), x::errors::CANCELLED);
    ASSERT_OCCURRED_AS(streamer.close(), x::errors::CANCELLED);
}
}
