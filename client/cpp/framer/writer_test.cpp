// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <future>
#include <memory>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
/// @brief it should correctly write a frame of telemetry to the DB.
TEST(WriterTests, testWriteBasic) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto now = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config(synnax::channel::keys_from_channels(time, data), now)
    ));

    auto frame = x::telem::Frame(2);
    frame.emplace(
        time.key,
        x::telem::Series(
            std::vector{
                (now + x::telem::SECOND),
                (now + x::telem::SECOND * 2),
                (now + x::telem::SECOND * 3),
                (now + x::telem::SECOND * 4),
                (now + x::telem::SECOND * 5),
                (now + x::telem::SECOND * 6),
                (now + x::telem::SECOND * 7),
                (now + x::telem::SECOND * 8),
            }
        )
    );
    frame.emplace(
        data.key,
        x::telem::Series(std::vector<float>{2, 3, 4, 5, 6, 7, 8, 9})
    );

    ASSERT_NIL(writer.write(frame));
    auto end = ASSERT_NIL_P(writer.commit());
    ASSERT_EQ(end, now + (x::telem::SECOND * 8 + 1));
    ASSERT_NIL(writer.close());
}

/// @brief it should return a validation error when attempting to open a writer on
/// a non-existent channel.
TEST(WriterTests, testOpenWriterOnNonexistentChannel) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const auto now = x::telem::Timestamp::now();
    ASSERT_OCCURRED_AS_P(
        client.telem.open_writer(
            synnax::framer::WriterConfig{
                std::vector<synnax::channel::Key>{time.key, 1000},
                now,
                std::vector{x::control::AUTHORITY_ABSOLUTE},
                x::control::Subject{"test_writer"},
            }
        ),
        x::errors::NOT_FOUND
    );
}

/// @brief it should return a validation error when attempting to write a frame with
/// an unknown channel.
TEST(WriterTests, testWriteToUnspecifiedChannel) {
    auto client = new_test_client();
    auto [time, _] = create_indexed_pair(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({time.key}, x::telem::Timestamp::now())
    ));
    auto frame = x::telem::Frame(1);
    frame.emplace(1000, x::telem::Series(x::telem::Timestamp::now()));
    ASSERT_OCCURRED_AS(writer.write(frame), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should end a wait once close ends the stream.
TEST(WriterTests, testWaitEndsOnClose) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            std::vector{time.key, data.key},
            x::telem::Timestamp::now(),
            std::vector{x::control::AUTHORITY_ABSOLUTE},
            x::control::Subject{"test_writer"},
        }
    ));
    auto waited = std::async(std::launch::async, [&writer] { writer.wait(); });
    ASSERT_NIL(writer.set_authority({}, {100}, false));
    ASSERT_NIL(writer.close());
    waited.get();
}

/// @brief it should commit and set authority with ack while another thread waits on
/// the stream.
TEST(WriterTests, testAcksWhileWaiting) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            std::vector{time.key, data.key},
            start,
            std::vector{x::control::AUTHORITY_ABSOLUTE},
            x::control::Subject{"test_writer"},
        }
    ));
    auto waited = std::async(std::launch::async, [&writer] { writer.wait(); });
    for (int i = 0; i < 20; i++) {
        auto frame = x::telem::Frame(2);
        frame.emplace(time.key, x::telem::Series(start + x::telem::SECOND * i));
        frame.emplace(data.key, x::telem::Series(static_cast<float>(i)));
        ASSERT_NIL(writer.write(frame));
        ASSERT_TRUE(ASSERT_NIL_P(writer.commit_result()).authorized);
        ASSERT_NIL(writer.set_authority({}, {200}, true));
    }
    ASSERT_NIL(writer.close());
    waited.get();
}

/// @brief it should end a wait when the Core sends an error for a write, and close
/// should return that error.
TEST(WriterTests, testWaitEndsOnACoreError) {
    auto client = new_test_client();
    auto [time, _] = create_indexed_pair(client);
    const auto now = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            std::vector{time.key},
            now,
            std::vector{x::control::AUTHORITY_ABSOLUTE},
            x::control::Subject{"test_writer"},
        }
    ));
    auto waited = std::async(std::launch::async, [&writer] { writer.wait(); });
    auto frame = x::telem::Frame(1);
    frame.emplace(
        time.key,
        x::telem::Series(
            std::vector<x::telem::Timestamp>{
                now + x::telem::SECOND * 2,
                now + x::telem::SECOND,
            }
        )
    );
    ASSERT_NIL(writer.write(frame));
    waited.get();
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should generate server-side timestamps for an auto-index writer opened
/// with only a data channel.
TEST(WriterTests, testAutoIndexDataOnly) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    synnax::framer::WriterConfig cfg{
        std::vector{data.key},
        x::telem::Timestamp(0),
        std::vector{x::control::AUTHORITY_ABSOLUTE},
        x::control::Subject{"auto_index_writer"},
    };
    cfg.auto_index = true;
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    auto frame = x::telem::Frame(1);
    frame.emplace(data.key, x::telem::Series(std::vector<float>{1, 2, 3, 4}));
    ASSERT_NIL(writer.write(frame));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
}

/// @brief an auto-index writer should accept a frame that omits the index series for an
/// index channel that is part of the writer's keys.
TEST(WriterTests, testAutoIndexMixedOmitIndex) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    synnax::framer::WriterConfig cfg{
        std::vector{time.key, data.key},
        x::telem::Timestamp(0),
        std::vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE},
        x::control::Subject{"auto_index_writer_mixed"},
    };
    cfg.auto_index = true;
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    auto frame = x::telem::Frame(1);
    frame.emplace(data.key, x::telem::Series(std::vector<float>{10, 20, 30}));
    ASSERT_NIL(writer.write(frame));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
}

/// @brief an auto-index writer should leave user-provided index timestamps untouched,
/// persisting the exact values the caller supplied.
TEST(WriterTests, testAutoIndexUserProvidedIndexUntouched) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);

    auto streamer = ASSERT_NIL_P(client.telem.open_streamer(
        synnax::framer::StreamerConfig{
            std::vector{time.key},
        }
    ));

    synnax::framer::WriterConfig cfg{
        std::vector{time.key, data.key},
        x::telem::Timestamp(200 * x::telem::SECOND),
        std::vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE},
        x::control::Subject{"auto_index_writer_user_provided"},
    };
    cfg.auto_index = true;
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));

    const std::vector<x::telem::Timestamp> expected{
        x::telem::Timestamp(200 * x::telem::SECOND),
        x::telem::Timestamp(201 * x::telem::SECOND),
        x::telem::Timestamp(202 * x::telem::SECOND),
    };
    auto frame = x::telem::Frame(2);
    frame.emplace(time.key, x::telem::Series(expected));
    frame.emplace(data.key, x::telem::Series(std::vector<float>{1, 2, 3}));
    ASSERT_NIL(writer.write(frame));
    ASSERT_NIL_P(writer.commit());

    auto res_frame = ASSERT_NIL_P(streamer.read());
    ASSERT_EQ(res_frame.size(), 1);
    const auto values = res_frame.series->at(0).values<int64_t>();
    ASSERT_EQ(values.size(), expected.size());
    for (size_t i = 0; i < expected.size(); i++)
        ASSERT_EQ(values[i], expected[i].nanoseconds());

    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief an auto-index writer should accept both user-provided and omitted index
/// series across separate write calls in the same session.
TEST(WriterTests, testAutoIndexMixedUserProvidedAndGenerated) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);

    auto streamer = ASSERT_NIL_P(client.telem.open_streamer(
        synnax::framer::StreamerConfig{
            std::vector{time.key},
        }
    ));

    synnax::framer::WriterConfig cfg{
        std::vector{time.key, data.key},
        x::telem::Timestamp(200 * x::telem::SECOND),
        std::vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE},
        x::control::Subject{"auto_index_writer_mixed_modes"},
    };
    cfg.auto_index = true;
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));

    const std::vector<x::telem::Timestamp> user_stamps{
        x::telem::Timestamp(200 * x::telem::SECOND),
        x::telem::Timestamp(201 * x::telem::SECOND),
    };

    auto user_frame = x::telem::Frame(2);
    user_frame.emplace(time.key, x::telem::Series(user_stamps));
    user_frame.emplace(data.key, x::telem::Series(std::vector<float>{1, 2}));
    ASSERT_NIL(writer.write(user_frame));

    auto auto_frame = x::telem::Frame(1);
    auto_frame.emplace(data.key, x::telem::Series(std::vector<float>{3, 4, 5}));
    ASSERT_NIL(writer.write(auto_frame));
    ASSERT_NIL_P(writer.commit());

    std::vector<x::telem::Timestamp> received;
    while (received.size() < user_stamps.size() + 3) {
        auto res_frame = ASSERT_NIL_P(streamer.read());
        for (const auto &ns: res_frame.series->at(0).values<int64_t>())
            received.emplace_back(ns);
    }
    ASSERT_EQ(received.size(), user_stamps.size() + 3);
    for (size_t i = 0; i < user_stamps.size(); i++)
        ASSERT_EQ(received[i].nanoseconds(), user_stamps[i].nanoseconds());
    for (size_t i = user_stamps.size(); i < received.size(); i++)
        ASSERT_GT(received[i].nanoseconds(), user_stamps.back().nanoseconds());

    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should return a validation error when attempting to write a frame with
/// a series that does not match the data type of the channel. The Core judges the data
/// type, so the error arrives at the next commit.
TEST(WriterTests, testWriteSeriesWithMismatchedDataType) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({time.key, data.key}, x::telem::Timestamp::now())
    ));
    auto frame = x::telem::Frame(2);
    frame.emplace(time.key, x::telem::Series(x::telem::Timestamp::now()));
    frame.emplace(data.key, x::telem::Series(std::vector<uint32_t>{1}));
    ASSERT_NIL(writer.write(frame));
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should return an error when attempting to open a writer on channels that
/// are already being written to and err_on_unauthorized is true.
TEST(WriterTests, testWriteErrOnUnauthorized) {
    auto client = new_test_client();
    auto time = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("err_on_unauthorized_time"),
        x::telem::TIMESTAMP_T,
        0,
        true
    ));
    auto data = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("err_on_unauthorized_data"),
        x::telem::UINT8_T,
        time.key,
        false
    ));
    auto w1 = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{time.key, data.key},
            .start = x::telem::Timestamp::now(),
            .authorities = std::
                vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"test_writer_1"},
            .err_on_unauthorized = true
        }
    ));
    auto [w2, err] = client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{time.key, data.key},
            .start = x::telem::Timestamp::now(),
            .authorities = std::
                vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"test_writer_2"},
            .err_on_unauthorized = true
        }
    );
    ASSERT_OCCURRED_AS(err, x::errors::UNAUTHORIZED);
    ASSERT_TRUE(err.message().contains("test_writer_1"));
}

/// @brief it should read a commit response without the unauthorized field as
/// authorized.
TEST(WriterTests, testCommitResultFromProto) {
    grpc::framer::WriterResponse res;
    res.set_end(5);
    const auto authorized = synnax::framer::CommitResult::from_proto(res);
    ASSERT_TRUE(authorized.authorized);
    ASSERT_EQ(authorized.end, x::telem::Timestamp(5));
    res.set_unauthorized(true);
    ASSERT_FALSE(synnax::framer::CommitResult::from_proto(res).authorized);
}

/// @brief it should report a commit without control and keep the writer open.
TEST(WriterTests, testCommitResultReportsControl) {
    auto client = new_test_client();
    auto time = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("commit_result_time"),
        x::telem::TIMESTAMP_T,
        0,
        true
    ));
    const auto start = x::telem::Timestamp::now();
    auto config = [&](const x::control::Authority authority, const std::string &key) {
        return synnax::framer::WriterConfig{
            .channels = std::vector{time.key},
            .start = start,
            .authorities = std::vector{authority},
            .subject = x::control::Subject{key},
            .enable_auto_commit = false,
        };
    };
    auto frame_at = [&](const x::telem::TimeSpan offset) {
        return x::telem::Frame(time.key, x::telem::Series(start + offset));
    };
    auto low = ASSERT_NIL_P(client.telem.open_writer(config(1, "low")));
    ASSERT_NIL(low.write(frame_at(x::telem::SECOND)));
    // The acknowledged command orders the write before the next writer opens.
    ASSERT_NIL(low.set_authority(1));
    auto high = ASSERT_NIL_P(
        client.telem.open_writer(config(x::control::AUTHORITY_ABSOLUTE, "high"))
    );
    const auto denied = ASSERT_NIL_P(low.commit_result());
    ASSERT_FALSE(denied.authorized);
    ASSERT_EQ(denied.end, x::telem::Timestamp(0));
    ASSERT_NIL(high.close());
    ASSERT_NIL(low.write(frame_at(2 * x::telem::SECOND)));
    const auto granted = ASSERT_NIL_P(low.commit_result());
    ASSERT_TRUE(granted.authorized);
    ASSERT_EQ(granted.end, start + 2 * x::telem::SECOND + 1);
    ASSERT_NIL(low.close());
}

/// @brief it should return an error when two writers share only an index channel and
/// err_on_unauthorized is true.
TEST(WriterTests, testWriteErrOnUnauthorizedSharedIndex) {
    auto client = new_test_client();
    auto time = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("shared_index_time"),
        x::telem::TIMESTAMP_T,
        0,
        true
    ));
    auto data_1 = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("shared_index_data_1"),
        x::telem::UINT8_T,
        time.key,
        false
    ));
    auto data_2 = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("shared_index_data_2"),
        x::telem::UINT8_T,
        time.key,
        false
    ));
    auto w1 = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{time.key, data_1.key},
            .start = x::telem::Timestamp::now(),
            .subject = x::control::Subject{"shared_index_w1"},
            .err_on_unauthorized = true
        }
    ));
    auto res = client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{time.key, data_2.key},
            .start = x::telem::Timestamp::now(),
            .subject = x::control::Subject{"shared_index_w2"},
            .err_on_unauthorized = true
        }
    );
    const auto err = res.second;
    ASSERT_OCCURRED_AS_P(std::move(res), x::errors::UNAUTHORIZED);
    ASSERT_TRUE(err.message().contains("shared_index_w1"));
    ASSERT_NIL(w1.close());
}

/// @brief it should correctly change the authority of a writer.
TEST(WriterTests, testSetAuthority) {
    auto client = new_test_client();
    auto time = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("set_authority_time"),
        x::telem::TIMESTAMP_T,
        0,
        true
    ));
    auto data1 = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("set_authority_data1"),
        x::telem::UINT8_T,
        time.key,
        false
    ));
    auto data2 = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("set_authority_data2"),
        x::telem::UINT8_T,
        time.key,
        false
    ));

    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{time.key, data1.key, data2.key},
            .start = x::telem::Timestamp::now(),
            .authorities =
                std::vector{
                    x::control::AUTHORITY_ABSOLUTE,
                    x::control::AUTHORITY_ABSOLUTE,
                    x::control::AUTHORITY_ABSOLUTE
                },
            .subject = x::control::Subject{"test_writer"},
            .err_on_unauthorized = true
        }
    ));

    // Test setting authority for all channels
    ASSERT_NIL(writer.set_authority(0));

    // Test setting authority for a single channel
    ASSERT_NIL(writer.set_authority(data1.key, x::control::AUTHORITY_ABSOLUTE));

    // Test setting different authorities for multiple channels
    ASSERT_NIL(writer.set_authority(
        std::vector{time.key, data2.key},
        std::vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE}
    ));

    ASSERT_NIL(writer.close());
}

/// @brief it should correctly set authority without waiting for acknowledgment.
TEST(WriterTests, testSetAuthorityFireAndForget) {
    auto client = new_test_client();
    auto time = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("set_authority_ff_time"),
        x::telem::TIMESTAMP_T,
        0,
        true
    ));
    auto data1 = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("set_authority_ff_data1"),
        x::telem::UINT8_T,
        time.key,
        false
    ));
    auto data2 = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("set_authority_ff_data2"),
        x::telem::UINT8_T,
        time.key,
        false
    ));

    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{time.key, data1.key, data2.key},
            .start = x::telem::Timestamp::now(),
            .authorities =
                std::vector{
                    x::control::AUTHORITY_ABSOLUTE,
                    x::control::AUTHORITY_ABSOLUTE,
                    x::control::AUTHORITY_ABSOLUTE
                },
            .subject = x::control::Subject{"test_writer_ff"},
            .err_on_unauthorized = true
        }
    ));

    ASSERT_NIL(writer.set_authority(
        std::vector{data1.key, data2.key},
        std::vector<x::control::Authority>{200, 200},
        false
    ));

    auto now = x::telem::Timestamp::now();
    auto frame = x::telem::Frame(3);
    frame.emplace(time.key, x::telem::Series(now + x::telem::SECOND));
    frame.emplace(data1.key, x::telem::Series(std::vector<uint8_t>{1}));
    frame.emplace(data2.key, x::telem::Series(std::vector<uint8_t>{2}));
    ASSERT_NIL(writer.write(frame));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
}

/// @brief it should allow a second writer to gain control after the first drops
/// authority via fire-and-forget.
TEST(WriterTests, testSetAuthorityFireAndForgetTakesEffect) {
    auto client = new_test_client();
    auto time = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("ff_effect_time"),
        x::telem::TIMESTAMP_T,
        0,
        true
    ));
    auto data = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("ff_effect_data"),
        x::telem::UINT8_T,
        time.key,
        false
    ));

    auto w1 = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{time.key, data.key},
            .start = x::telem::Timestamp::now(),
            .authorities = std::
                vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"writer_1"},
            .err_on_unauthorized = true
        }
    ));

    ASSERT_NIL(w1.set_authority(
        std::vector{time.key, data.key},
        std::vector<x::control::Authority>{0, 0},
        false
    ));

    // The release is not acknowledged, so a writer opened right after it can still be
    // locked out. Retry until the release lands.
    const auto take_control = [&]() -> x::errors::Error {
        auto [w2, open_err] = client.telem.open_writer(
            synnax::framer::WriterConfig{
                .channels = std::vector{time.key, data.key},
                .start = x::telem::Timestamp::now(),
                .authorities =
                    std::vector{
                        x::control::AUTHORITY_ABSOLUTE,
                        x::control::AUTHORITY_ABSOLUTE
                    },
                .subject = x::control::Subject{"writer_2"},
                .err_on_unauthorized = true
            }
        );
        if (open_err) return open_err;
        const auto now = x::telem::Timestamp::now();
        auto frame = x::telem::Frame(2);
        frame.emplace(time.key, x::telem::Series(now + x::telem::SECOND));
        frame.emplace(data.key, x::telem::Series(std::vector<uint8_t>{42}));
        auto err = w2.write(frame);
        if (!err) err = w2.commit().second;
        const auto close_err = w2.close();
        return err ? err : close_err;
    };
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        take_control(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(50)
    );

    ASSERT_NIL(w1.close());
}

/// @brief close can be called as many times as desired and should not return an error
/// when the writer has a nominal shutdown.
TEST(WriterTests, testCloseIdempotency) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto now = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config(synnax::channel::keys_from_channels(time, data), now)
    ));

    auto frame = x::telem::Frame(2);
    frame.emplace(time.key, x::telem::Series(now));
    frame.emplace(data.key, x::telem::Series(std::vector<float>{2}));

    ASSERT_NIL(writer.write(frame));
    auto end = ASSERT_NIL_P(writer.commit());
    ASSERT_EQ(end, now + 1 * x::telem::NANOSECOND);
    ASSERT_NIL(writer.close());
    ASSERT_NIL(writer.close());
    ASSERT_NIL(writer.close());
    ASSERT_NIL(writer.close());
    ASSERT_NIL(writer.close());
    ASSERT_NIL(writer.close());
}

/// @brief set_authority should return a validation error when keys and authorities
/// sizes are mismatched.
TEST(WriterTests, testSetAuthorityMismatchedSizes) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({time.key, data.key}, x::telem::Timestamp::now())
    ));
    ASSERT_OCCURRED_AS(
        writer.set_authority(
            std::vector{time.key, data.key},
            std::vector<x::control::Authority>{200, 200, 200}
        ),
        x::errors::VALIDATION
    );
    ASSERT_NIL(writer.close());
}

/// @brief set_authority should return a validation error when multiple authorities
/// are provided with no keys.
TEST(WriterTests, testSetAuthorityMultipleAuthoritiesNoKeys) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({time.key, data.key}, x::telem::Timestamp::now())
    ));
    ASSERT_OCCURRED_AS(
        writer.set_authority({}, std::vector<x::control::Authority>{200, 100}),
        x::errors::VALIDATION
    );
    ASSERT_NIL(writer.close());
}

/// @brief once a writer encounters an error, it should continually return that error
/// on any subsequent method calls.
TEST(WriterTests, testErrorCommunication) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({time.key, data.key}, x::telem::Timestamp::now())
    ));
    auto frame = x::telem::Frame(2);
    frame.emplace(time.key, x::telem::Series(x::telem::Timestamp::now()));
    frame.emplace(data.key, x::telem::Series(std::vector<uint32_t>{1}));
    ASSERT_NIL(writer.write(frame));
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.set_authority(3), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.set_authority(255), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.write(frame), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should return SAMPLES_DROPPED on close when nothing stamps the index of
/// the written samples.
TEST(WriterTests, testCloseReturnsSamplesDropped) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config({data.key}, x::telem::Timestamp::now())
    ));
    auto frame = x::telem::Frame(1);
    frame.emplace(data.key, x::telem::Series(std::vector<float>(40, 1.0F)));
    ASSERT_NIL(writer.write(frame));
    ASSERT_NIL_P(writer.commit());
    const auto err = writer.close();
    ASSERT_TRUE(err.matches(x::errors::SAMPLES_DROPPED));
    ASSERT_TRUE(err.matches(x::errors::VALIDATION));
    ASSERT_NE(
        err.data().find("channel \"" + data.name + "\": count 40: dropped samples"),
        std::string::npos
    );
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(
        IteratorConfig{
            .channels = {data.key},
            .bounds = x::telem::TimeRange(
                x::telem::Timestamp::zero(),
                x::telem::Timestamp::max()
            ),
        }
    ));
    ASSERT_FALSE(ASSERT_NIL_P(iter.seek_ge(x::telem::Timestamp::zero())));
    ASSERT_NIL(iter.close());
}

/// @brief it should store each sample of each channel that a writer sends before
/// another writer sends its stamp at that stamp.
TEST(WriterTests, testStoresSamplesWrittenBeforeTheirStamps) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto text = ASSERT_NIL_P(
        client.channels.create(data.name + "_text", x::telem::STRING_T, time.key)
    );
    const auto start = x::telem::Timestamp::now();
    std::vector<float> values;
    std::vector<std::string> texts;
    std::vector<x::telem::Timestamp> stamps;
    for (int i = 0; i < 10; i++) {
        values.push_back(static_cast<float>(i));
        texts.push_back("s" + std::to_string(i));
        stamps.push_back(start + x::telem::SECOND * i);
    }
    auto data_writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config({data.key, text.key}, start))
    );
    auto data_frame = x::telem::Frame(2);
    data_frame.emplace(data.key, x::telem::Series(values));
    data_frame.emplace(text.key, x::telem::Series(texts));
    ASSERT_NIL(data_writer.write(data_frame));
    auto time_writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config({time.key}, start))
    );
    auto time_frame = x::telem::Frame(1);
    time_frame.emplace(time.key, x::telem::Series(stamps));
    ASSERT_NIL(time_writer.write(time_frame));
    ASSERT_NIL_P(time_writer.commit());
    ASSERT_NIL(time_writer.close());
    ASSERT_NIL_P(data_writer.commit());
    ASSERT_NIL(data_writer.close());
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(
        IteratorConfig{
            .channels = {data.key, text.key},
            .bounds = x::telem::TimeRange(start, start + x::telem::SECOND * 10),
        }
    ));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start)));
    for (std::size_t v = 0; v < values.size(); v++) {
        ASSERT_TRUE(ASSERT_NIL_P(iter.next(x::telem::SECOND)));
        std::vector<float> got;
        std::vector<std::string> got_text;
        for (std::size_t i = 0; i < iter.value.size(); i++) {
            const auto &s = iter.value.series->at(i);
            const auto key = iter.value.channels->at(i);
            if (key == data.key) {
                const auto vals = s.values<float>();
                got.insert(got.end(), vals.begin(), vals.end());
            } else if (key == text.key) {
                const auto vals = s.strings();
                got_text.insert(got_text.end(), vals.begin(), vals.end());
            }
        }
        ASSERT_EQ(got, std::vector<float>{values[v]});
        ASSERT_EQ(got_text, std::vector<std::string>{texts[v]});
    }
    ASSERT_NIL(iter.close());
}

/// @brief it should fail the commit of an open writer with CANCELLED once its canceler
/// cancels.
TEST(WriterTests, CancelsOpenWriter) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const auto canceler = std::make_shared<freighter::Canceler>();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        absolute_writer_config(
            channel::keys_from_channels(time, data),
            x::telem::Timestamp::now()
        ),
        canceler
    ));
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::CANCELLED);
    ASSERT_OCCURRED_AS(writer.close(), x::errors::CANCELLED);
}
}
