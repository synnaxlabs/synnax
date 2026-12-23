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
#include <cstdint>
#include <future>
#include <memory>
#include <string>
#include <thread>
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
    const auto data = create_stored_channel(client);
    auto now = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(timed_writer_config({data.key}, now))
    );

    auto frame = x::telem::Frame(1);
    frame.emplace_time(
        0,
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
    const auto data = create_stored_channel(client);
    const auto now = x::telem::Timestamp::now();
    ASSERT_OCCURRED_AS_P(
        client.telem.open_writer(
            synnax::framer::WriterConfig{
                std::vector<synnax::channel::Key>{data.key, 1000},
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
    const auto data = create_stored_channel(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        timed_writer_config({data.key}, x::telem::Timestamp::now())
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
    const auto data = create_stored_channel(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        timed_writer_config({data.key}, x::telem::Timestamp::now())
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
    const auto data = create_stored_channel(client);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(timed_writer_config({data.key}, start))
    );
    auto waited = std::async(std::launch::async, [&writer] { writer.wait(); });
    for (int i = 0; i < 20; i++) {
        auto frame = x::telem::Frame(1);
        frame.emplace_time(0, x::telem::Series(start + x::telem::SECOND * i));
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
    const auto data = create_stored_channel(client);
    const auto now = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(timed_writer_config({data.key}, now))
    );
    auto waited = std::async(std::launch::async, [&writer] { writer.wait(); });
    auto frame = x::telem::Frame(1);
    frame.emplace(data.key, x::telem::Series(std::vector<float>{1, 2}));
    frame.emplace_time(
        0,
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

/// @brief it should return a validation error when attempting to write a frame with
/// a series that does not match the data type of the channel. The Core judges the data
/// type, so the error arrives at the next commit.
TEST(WriterTests, testWriteSeriesWithMismatchedDataType) {
    auto client = new_test_client();
    const auto data = create_stored_channel(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        timed_writer_config({data.key}, x::telem::Timestamp::now())
    ));
    auto frame = x::telem::Frame(1);
    frame.emplace_time(0, x::telem::Series(x::telem::Timestamp::now()));
    frame.emplace(data.key, x::telem::Series(std::vector<uint32_t>{1}));
    ASSERT_NIL(writer.write(frame));
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should write a series in the data type that the writer names for a
/// channel, and store it in that type.
TEST(WriterTests, testWriteNamedDataType) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto cfg = absolute_writer_config({time.key, data.key}, start);
    cfg.data_types = {{data.key, x::telem::UINT32_T}};
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    auto frame = x::telem::Frame(2);
    frame.emplace(time.key, x::telem::Series(start));
    frame.emplace(data.key, x::telem::Series(std::vector<uint32_t>{7}));
    ASSERT_NIL(writer.write(frame));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(
        IteratorConfig{
            .channels = {data.key},
            .bounds = x::telem::TimeRange(start, start + x::telem::SECOND),
        }
    ));
    ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(start)));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next(x::telem::SECOND)));
    ASSERT_EQ(iter.value.size(), 1);
    const auto &got = iter.value.series->at(0);
    ASSERT_EQ(got.data_type(), x::telem::UINT32_T);
    ASSERT_EQ(got.values<uint32_t>(), std::vector<uint32_t>{7});
    ASSERT_NIL(iter.close());
}

/// @brief it should refuse to open a writer that names another data type for an index
/// channel.
TEST(WriterTests, testOpenWriterRefusesAnotherTypeForAnIndex) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    auto cfg = absolute_writer_config({time.key, data.key}, x::telem::Timestamp::now());
    cfg.data_types = {{time.key, x::telem::INT64_T}};
    ASSERT_OCCURRED_AS_P(client.telem.open_writer(cfg), x::errors::VALIDATION);
}

/// @brief it should return an error when attempting to open a writer on channels that
/// are already being written to and err_on_unauthorized is true.
TEST(WriterTests, testWriteErrOnUnauthorized) {
    auto client = new_test_client();
    const auto data = create_stored_channel(client, x::telem::UINT8_T);
    auto w1 = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{data.key},
            .start = x::telem::Timestamp::now(),
            .authorities = std::vector{x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"test_writer_1"},
            .err_on_unauthorized = true,
            .time_groups = {{data.key}},
        }
    ));
    auto [w2, err] = client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{data.key},
            .start = x::telem::Timestamp::now(),
            .authorities = std::vector{x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"test_writer_2"},
            .err_on_unauthorized = true,
            .time_groups = {{data.key}},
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
    const auto data = create_stored_channel(client);
    const auto start = x::telem::Timestamp::now();
    auto config = [&](const x::control::Authority authority, const std::string &key) {
        return synnax::framer::WriterConfig{
            .channels = std::vector{data.key},
            .start = start,
            .authorities = std::vector{authority},
            .subject = x::control::Subject{key},
            .enable_auto_commit = false,
            .time_groups = {{data.key}},
        };
    };
    auto frame_at = [&](const x::telem::TimeSpan offset) {
        x::telem::Frame frame(data.key, x::telem::Series(1.0f));
        frame.emplace_time(0, x::telem::Series(start + offset));
        return frame;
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
    auto time = create_index_channel(client, "shared_index_time");
    auto data_1 = create_indexed_channel(
        client,
        "shared_index_data_1",
        x::telem::UINT8_T,
        time.key
    );
    auto data_2 = create_indexed_channel(
        client,
        "shared_index_data_2",
        x::telem::UINT8_T,
        time.key
    );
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
    const auto data1 = create_stored_channel(client, x::telem::UINT8_T);
    const auto data2 = create_stored_channel(client, x::telem::UINT8_T);

    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{data1.key, data2.key},
            .start = x::telem::Timestamp::now(),
            .authorities = std::
                vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"test_writer"},
            .err_on_unauthorized = true,
            .time_groups = {{data1.key, data2.key}},
        }
    ));

    // Test setting authority for all channels
    ASSERT_NIL(writer.set_authority(0));

    // Test setting authority for a single channel
    ASSERT_NIL(writer.set_authority(data1.key, x::control::AUTHORITY_ABSOLUTE));

    // Test setting different authorities for multiple channels
    ASSERT_NIL(writer.set_authority(
        std::vector{data1.key, data2.key},
        std::vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE}
    ));

    ASSERT_NIL(writer.close());
}

/// @brief it should correctly set authority without waiting for acknowledgment.
TEST(WriterTests, testSetAuthorityFireAndForget) {
    auto client = new_test_client();
    const auto data1 = create_stored_channel(client, x::telem::UINT8_T);
    const auto data2 = create_stored_channel(client, x::telem::UINT8_T);

    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{data1.key, data2.key},
            .start = x::telem::Timestamp::now(),
            .authorities = std::
                vector{x::control::AUTHORITY_ABSOLUTE, x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"test_writer_ff"},
            .err_on_unauthorized = true,
            .time_groups = {{data1.key, data2.key}},
        }
    ));

    ASSERT_NIL(writer.set_authority(
        std::vector{data1.key, data2.key},
        std::vector<x::control::Authority>{200, 200},
        false
    ));

    auto now = x::telem::Timestamp::now();
    auto frame = x::telem::Frame(2);
    frame.emplace_time(0, x::telem::Series(now + x::telem::SECOND));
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
    const auto data = create_stored_channel(client, x::telem::UINT8_T);

    auto w1 = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = std::vector{data.key},
            .start = x::telem::Timestamp::now(),
            .authorities = std::vector{x::control::AUTHORITY_ABSOLUTE},
            .subject = x::control::Subject{"writer_1"},
            .err_on_unauthorized = true,
            .time_groups = {{data.key}},
        }
    ));

    ASSERT_NIL(w1.set_authority(
        std::vector{data.key},
        std::vector<x::control::Authority>{0},
        false
    ));

    // The release is not acknowledged, so a writer opened right after it can still be
    // locked out. Retry until the release lands.
    const auto take_control = [&]() -> x::errors::Error {
        auto [w2, open_err] = client.telem.open_writer(
            synnax::framer::WriterConfig{
                .channels = std::vector{data.key},
                .start = x::telem::Timestamp::now(),
                .authorities = std::vector{x::control::AUTHORITY_ABSOLUTE},
                .subject = x::control::Subject{"writer_2"},
                .err_on_unauthorized = true,
                .time_groups = {{data.key}},
            }
        );
        if (open_err) return open_err;
        const auto now = x::telem::Timestamp::now();
        auto frame = x::telem::Frame(1);
        frame.emplace_time(0, x::telem::Series(now + x::telem::SECOND));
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
    const auto data = create_stored_channel(client);
    auto now = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(timed_writer_config({data.key}, now))
    );

    auto frame = x::telem::Frame(1);
    frame.emplace_time(0, x::telem::Series(now));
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
    const auto data = create_stored_channel(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        timed_writer_config({data.key}, x::telem::Timestamp::now())
    ));
    ASSERT_OCCURRED_AS(
        writer.set_authority(
            std::vector{data.key},
            std::vector<x::control::Authority>{200, 200}
        ),
        x::errors::VALIDATION
    );
    ASSERT_NIL(writer.close());
}

/// @brief set_authority should return a validation error when multiple authorities
/// are provided with no keys.
TEST(WriterTests, testSetAuthorityMultipleAuthoritiesNoKeys) {
    auto client = new_test_client();
    const auto data = create_stored_channel(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        timed_writer_config({data.key}, x::telem::Timestamp::now())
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
    const auto data = create_stored_channel(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        timed_writer_config({data.key}, x::telem::Timestamp::now())
    ));
    auto frame = x::telem::Frame(1);
    frame.emplace_time(0, x::telem::Series(x::telem::Timestamp::now()));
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
    auto text = create_indexed_channel(client, "text", x::telem::STRING_T, time.key);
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
    const auto data = create_stored_channel(client);
    const auto canceler = std::make_shared<freighter::Canceler>();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        timed_writer_config({data.key}, x::telem::Timestamp::now()),
        canceler
    ));
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::CANCELLED);
    ASSERT_OCCURRED_AS(writer.close(), x::errors::CANCELLED);
}

namespace {
/// @brief returns a timestamp series of start plus each offset in seconds.
x::telem::Series
seconds_after(const x::telem::Timestamp start, const std::vector<int> &offsets) {
    std::vector<x::telem::Timestamp> out;
    out.reserve(offsets.size());
    for (const auto o: offsets)
        out.push_back(start + x::telem::SECOND * o);
    return x::telem::Series(out);
}

/// @brief returns the nanoseconds of start plus each offset in seconds.
std::vector<std::int64_t>
nanos_after(const x::telem::Timestamp start, const std::vector<int> &offsets) {
    std::vector<std::int64_t> out;
    out.reserve(offsets.size());
    for (const auto o: offsets)
        out.push_back((start + x::telem::SECOND * o).nanoseconds());
    return out;
}

/// @brief reads every stored sample of the timestamp channel key from start on.
std::vector<std::int64_t> read_stamps(
    const synnax::Synnax &client,
    const channel::Key key,
    const x::telem::Timestamp start
) {
    auto iter = ASSERT_NIL_P(client.telem.open_iterator(
        IteratorConfig{
            .channels = {key},
            .bounds = {start, start + x::telem::HOUR},
        }
    ));
    std::vector<std::int64_t> out;
    if (!ASSERT_NIL_P(iter.seek_ge(start))) return out;
    while (ASSERT_NIL_P(iter.next(AUTO_SPAN))) {
        for (std::size_t i = 0; i < iter.value.size(); i++) {
            if (iter.value.channels->at(i) != key) continue;
            const auto vals = iter.value.series->at(i).values<std::int64_t>();
            out.insert(out.end(), vals.begin(), vals.end());
        }
    }
    EXPECT_NIL(iter.close());
    return out;
}

/// @brief returns a writer config for keys, split into groups.
WriterConfig grouped_config(
    const std::vector<channel::Key> &keys,
    const x::telem::Timestamp start,
    std::vector<std::vector<channel::Key>> groups
) {
    auto cfg = absolute_writer_config(keys, start, "time_groups_writer");
    cfg.time_groups = std::move(groups);
    return cfg;
}
}

/// @brief it should store the time of each group under the index of its channels.
TEST(WriterTests, TimeGroupsWriteEachGroupTime) {
    auto client = new_test_client();
    auto [time_a, data_a] = create_indexed_pair(client);
    auto [time_b, data_b] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        grouped_config({data_a.key, data_b.key}, start, {{data_a.key}, {data_b.key}})
    ));
    x::telem::Frame fr(2);
    fr.emplace(data_a.key, x::telem::Series(std::vector<float>{1, 2}));
    fr.emplace(data_b.key, x::telem::Series(std::vector<float>{3}));
    fr.emplace_time(0, seconds_after(start, {1, 2}));
    fr.emplace_time(1, seconds_after(start, {5}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    EXPECT_EQ(read_stamps(client, time_a.key, start), nanos_after(start, {1, 2}));
    EXPECT_EQ(read_stamps(client, time_b.key, start), nanos_after(start, {5}));
}

/// @brief it should store the time of groups that arrive in separate frames.
TEST(WriterTests, TimeGroupsInSeparateFrames) {
    auto client = new_test_client();
    auto [time_a, data_a] = create_indexed_pair(client);
    auto [time_b, data_b] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        grouped_config({data_a.key, data_b.key}, start, {{data_a.key}, {data_b.key}})
    ));
    for (int i = 0; i < 3; i++) {
        x::telem::Frame a(1);
        a.emplace(data_a.key, x::telem::Series(std::vector<float>{1}));
        a.emplace_time(0, seconds_after(start, {1 + 2 * i}));
        ASSERT_NIL(writer.write(a));
        x::telem::Frame b(1);
        b.emplace(data_b.key, x::telem::Series(std::vector<float>{2}));
        b.emplace_time(1, seconds_after(start, {2 + 2 * i}));
        ASSERT_NIL(writer.write(b));
    }
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    EXPECT_EQ(read_stamps(client, time_a.key, start), nanos_after(start, {1, 3, 5}));
    EXPECT_EQ(read_stamps(client, time_b.key, start), nanos_after(start, {2, 4, 6}));
}

/// @brief it should store equal times of groups that share an index once, and refuse
/// times that differ.
TEST(WriterTests, TimeGroupsThatShareAnIndex) {
    auto client = new_test_client();
    auto [time, data_a] = create_indexed_pair(client);
    auto data_b = create_indexed_channel(client, "data", x::telem::FLOAT32_T, time.key);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        grouped_config({data_a.key, data_b.key}, start, {{data_a.key}, {data_b.key}})
    ));
    x::telem::Frame fr(2);
    fr.emplace(data_a.key, x::telem::Series(std::vector<float>{1}));
    fr.emplace(data_b.key, x::telem::Series(std::vector<float>{2}));
    fr.emplace_time(0, seconds_after(start, {1}));
    fr.emplace_time(1, seconds_after(start, {1}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    fr.clear();
    fr.emplace(data_a.key, x::telem::Series(std::vector<float>{1}));
    fr.emplace(data_b.key, x::telem::Series(std::vector<float>{2}));
    fr.emplace_time(0, seconds_after(start, {2}));
    fr.emplace_time(1, seconds_after(start, {3}));
    const auto err = writer.write(fr);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "time group 0 and time group 1 share a clock, so their times must be equal"
    );
    EXPECT_EQ(read_stamps(client, time.key, start), nanos_after(start, {1}));
}

/// @brief it should refuse a frame that holds time on a writer with no time groups.
TEST(WriterTests, TimeWithoutTimeGroupsFails) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config({time.key, data.key}, start))
    );
    x::telem::Frame fr(2);
    fr.emplace(data.key, x::telem::Series(std::vector<float>{1}));
    fr.emplace(time.key, seconds_after(start, {1}));
    fr.emplace_time(0, seconds_after(start, {1}));
    const auto err = writer.write(fr);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "the writer declares no time_groups, so a frame cannot hold time by group"
    );
}

/// @brief it should copy the time of a group under each index of its channels.
TEST(WriterTests, TimeGroupOverTwoIndexes) {
    auto client = new_test_client();
    auto [time_a, data_a] = create_indexed_pair(client);
    auto [time_b, data_b] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        grouped_config({data_a.key, data_b.key}, start, {{data_a.key, data_b.key}})
    ));
    x::telem::Frame fr(2);
    fr.emplace(data_a.key, x::telem::Series(std::vector<float>{1, 2}));
    fr.emplace(data_b.key, x::telem::Series(std::vector<float>{3, 4}));
    fr.emplace_time(0, seconds_after(start, {1, 2}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    EXPECT_EQ(read_stamps(client, time_a.key, start), nanos_after(start, {1, 2}));
    EXPECT_EQ(read_stamps(client, time_b.key, start), nanos_after(start, {1, 2}));
}

/// @brief it should map each group to its own clock when the index channels of the
/// groups were created in the reverse order of the groups.
TEST(WriterTests, TimeGroupsWithIndexesCreatedInReverse) {
    auto client = new_test_client();
    auto [time_b, data_b] = create_indexed_pair(client);
    auto [time_a, data_a] = create_indexed_pair(client);
    ASSERT_LT(time_b.key, time_a.key);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        grouped_config({data_a.key, data_b.key}, start, {{data_a.key}, {data_b.key}})
    ));
    x::telem::Frame fr(2);
    fr.emplace(data_a.key, x::telem::Series(std::vector<float>{1}));
    fr.emplace(data_b.key, x::telem::Series(std::vector<float>{2, 3}));
    fr.emplace_time(0, seconds_after(start, {1}));
    fr.emplace_time(1, seconds_after(start, {2, 3}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    EXPECT_EQ(read_stamps(client, time_a.key, start), nanos_after(start, {1}));
    EXPECT_EQ(read_stamps(client, time_b.key, start), nanos_after(start, {2, 3}));
}

/// @brief it should write a frame that holds only one group of two.
TEST(WriterTests, FrameWithOneOfTwoTimeGroups) {
    auto client = new_test_client();
    auto [time_a, data_a] = create_indexed_pair(client);
    auto [time_b, data_b] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        grouped_config({data_a.key, data_b.key}, start, {{data_a.key}, {data_b.key}})
    ));
    x::telem::Frame fr(1);
    fr.emplace(data_b.key, x::telem::Series(std::vector<float>{1}));
    fr.emplace_time(1, seconds_after(start, {4}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    EXPECT_TRUE(read_stamps(client, time_a.key, start).empty());
    EXPECT_EQ(read_stamps(client, time_b.key, start), nanos_after(start, {4}));
}

/// @brief it should store the time of a group under an index channel that the writer
/// also opens by key.
TEST(WriterTests, TimeGroupBesideItsIndexInTheOpen) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        grouped_config({time.key, data.key}, start, {{data.key}})
    ));
    x::telem::Frame fr(1);
    fr.emplace(data.key, x::telem::Series(std::vector<float>{1, 2}));
    fr.emplace_time(0, seconds_after(start, {1, 2}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    EXPECT_EQ(read_stamps(client, time.key, start), nanos_after(start, {1, 2}));
}

/// @brief it should keep writing time by group after a change of authority.
TEST(WriterTests, TimeGroupsAcrossSetAuthority) {
    auto client = new_test_client();
    auto [time_a, data_a] = create_indexed_pair(client);
    auto [time_b, data_b] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        grouped_config({data_a.key, data_b.key}, start, {{data_a.key}, {data_b.key}})
    ));
    x::telem::Frame a(1);
    a.emplace(data_a.key, x::telem::Series(std::vector<float>{1}));
    a.emplace_time(0, seconds_after(start, {1}));
    ASSERT_NIL(writer.write(a));
    ASSERT_NIL(writer.set_authority(x::control::Authority(100)));
    x::telem::Frame b(1);
    b.emplace(data_b.key, x::telem::Series(std::vector<float>{2}));
    b.emplace_time(1, seconds_after(start, {2}));
    ASSERT_NIL(writer.write(b));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    EXPECT_EQ(read_stamps(client, time_a.key, start), nanos_after(start, {1}));
    EXPECT_EQ(read_stamps(client, time_b.key, start), nanos_after(start, {2}));
}

/// @brief it should leave out the samples of a write whose time does not fit, store
/// the rest, name the lost ones to on_late, and stay open.
TEST(WriterTests, LeavesOutLateSamplesAndGoesOn) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    std::vector<LateSamples> late;
    auto cfg = grouped_config({data.key}, start, {{data.key}});
    cfg.on_late = [&late](const LateSamples &l) { late.push_back(l); };
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    const auto write = [&](const std::vector<int> &offsets) {
        x::telem::Frame fr(1);
        fr.emplace(data.key, x::telem::Series(std::vector<float>(offsets.size(), 1)));
        fr.emplace_time(0, seconds_after(start, offsets));
        return writer.write(fr);
    };
    ASSERT_NIL(write({1, 2, 3}));
    ASSERT_NIL(write({2, 3, 4}));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(write({5}));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    ASSERT_EQ(late.size(), 1);
    EXPECT_EQ(late[0].clock, time.key);
    EXPECT_EQ(late[0].keys, std::vector{data.key});
    EXPECT_EQ(late[0].samples, 2);
    EXPECT_EQ(late[0].stamp, start + 3 * x::telem::SECOND);
    EXPECT_EQ(late[0].last, start + 3 * x::telem::SECOND);
    EXPECT_EQ(late[0].outcome, LateOutcome::LeftOut);
    EXPECT_EQ(
        read_stamps(client, time.key, start),
        nanos_after(start, {1, 2, 3, 4, 5})
    );
}

/// @brief it should store a command that is old for another subject, and name it to
/// on_late as old.
TEST(WriterTests, NamesAnOldCommand) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const std::vector keys{time.key, data.key};
    const auto click = x::telem::Timestamp::now();
    const auto command = [&keys](const x::telem::Timestamp at) {
        x::telem::Frame fr(2);
        fr.emplace(keys[0], x::telem::Series(at));
        fr.emplace(keys[1], x::telem::Series(std::vector<float>{1}));
        return fr;
    };
    auto person = ASSERT_NIL_P(
        client.telem.open_writer(absolute_writer_config(keys, click, "person"))
    );
    ASSERT_NIL(person.write(command(click)));
    ASSERT_NIL(person.close());
    const auto older = click - 2 * x::telem::SECOND;
    std::vector<LateSamples> late;
    auto cfg = absolute_writer_config(keys, older, "automation");
    cfg.on_late = [&late](const LateSamples &l) { late.push_back(l); };
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    ASSERT_NIL(writer.write(command(older)));
    ASSERT_NIL(writer.close());
    ASSERT_EQ(late.size(), 1);
    EXPECT_EQ(late[0].outcome, LateOutcome::Old);
    EXPECT_EQ(late[0].keys, std::vector{data.key});
    EXPECT_EQ(late[0].stamp, older);
    EXPECT_EQ(late[0].last, click);
    EXPECT_EQ(read_stamps(client, time.key, older), nanos_after(older, {0, 2}));
}

/// @brief it should name lost samples to on_late on the thread that waits, with no
/// later call of the writer.
TEST(WriterTests, NamesLateSamplesToAWaitingThread) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    std::atomic<std::int64_t> lost = 0;
    auto cfg = grouped_config({data.key}, start, {{data.key}});
    cfg.on_late = [&lost](const LateSamples &l) { lost += l.samples; };
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    std::thread waiter([&writer] { writer.wait(); });
    for (int i = 0; i < 2; i++) {
        x::telem::Frame fr(1);
        fr.emplace(data.key, x::telem::Series(std::vector<float>{1}));
        fr.emplace_time(0, seconds_after(start, {1}));
        EXPECT_NIL(writer.write(fr));
    }
    EXPECT_EVENTUALLY_EQ(lost.load(), 1);
    EXPECT_NIL(writer.close());
    waiter.join();
}

/// @brief it should let the Core stamp each frame on arrival.
TEST(WriterTests, ArrivalTimed) {
    auto client = new_test_client();
    auto [time, data] = create_indexed_pair(client);
    const auto start = x::telem::Timestamp::now();
    auto cfg = absolute_writer_config({data.key}, start, "arrival_timed_writer");
    cfg.arrival_timed = true;
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    x::telem::Frame fr(1);
    fr.emplace(data.key, x::telem::Series(std::vector<float>{1, 2, 3}));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    const auto got = read_stamps(client, time.key, start);
    ASSERT_EQ(got.size(), 3);
    EXPECT_GE(got[0], start.nanoseconds());
    EXPECT_LT(got[0], got[1]);
    EXPECT_LT(got[1], got[2]);
}

/// @returns the float samples of key in bounds, in time order.
std::vector<float> read_floats(
    const synnax::Synnax &client,
    const channel::Key key,
    const x::telem::TimeRange bounds
) {
    auto iter = ASSERT_NIL_P(
        client.telem.open_iterator(IteratorConfig{.channels = {key}, .bounds = bounds})
    );
    std::vector<float> out;
    if (!ASSERT_NIL_P(iter.seek_ge(bounds.start))) return out;
    while (ASSERT_NIL_P(iter.next(AUTO_SPAN))) {
        for (std::size_t i = 0; i < iter.value.size(); i++) {
            if (iter.value.channels->at(i) != key) continue;
            const auto vals = iter.value.series->at(i).values<float>();
            out.insert(out.end(), vals.begin(), vals.end());
        }
    }
    EXPECT_NIL(iter.close());
    return out;
}

/// @returns a data channel, and its source, which holds three samples a second apart
/// from start.
std::pair<channel::Channel, channel::Channel>
create_time_of_pair(synnax::Synnax &client, const x::telem::Timestamp start) {
    const auto source = create_stored_channel(client);
    const auto data = create_stored_channel(client);
    auto writer = ASSERT_NIL_P(
        client.telem.open_writer(timed_writer_config({source.key}, start))
    );
    x::telem::Frame fr(1);
    fr.emplace(source.key, x::telem::Series(std::vector<float>{1, 2, 3}));
    fr.emplace_time(
        0,
        x::telem::Series(
            std::vector{start, start + x::telem::SECOND, start + x::telem::SECOND * 2}
        )
    );
    EXPECT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    EXPECT_NIL(writer.close());
    return {data, source};
}

/// @brief it should store each sample of a time_of writer at the time of the next
/// sample of its source, from the sample at its start.
TEST(WriterTests, TimeOfStoresSamplesAtTheTimesOfItsSource) {
    auto client = new_test_client();
    const auto start = x::telem::Timestamp::now();
    auto [data, source] = create_time_of_pair(client, start);
    auto cfg = absolute_writer_config({data.key}, start, "time_of_writer");
    cfg.time_of = source.key;
    auto writer = ASSERT_NIL_P(client.telem.open_writer(cfg));
    ASSERT_NIL(writer.write(
        x::telem::Frame(data.key, x::telem::Series(std::vector<float>{10, 20}))
    ));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    EXPECT_EQ(
        read_floats(client, data.key, {start, start + x::telem::HOUR}),
        (std::vector<float>{10, 20})
    );
    EXPECT_EQ(
        read_floats(
            client,
            data.key,
            {start + x::telem::SECOND, start + x::telem::SECOND * 2}
        ),
        (std::vector<float>{20})
    );
}

/// @brief it should refuse a time_of writer whose start is not a sample of its source,
/// with a validation error on time_of.
TEST(WriterTests, TimeOfRefusesAStartBetweenTheSamplesOfItsSource) {
    auto client = new_test_client();
    const auto start = x::telem::Timestamp::now();
    auto [data, source] = create_time_of_pair(client, start);
    auto cfg = absolute_writer_config(
        {data.key},
        start + x::telem::MILLISECOND * 500,
        "time_of_writer"
    );
    cfg.time_of = source.key;
    const auto err = client.telem.open_writer(cfg).second;
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("time_of"), std::string::npos) << err;
}
}
