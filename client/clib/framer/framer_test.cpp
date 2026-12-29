// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstring>
#include <map>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/clib/synnax.h"
#include "client/clib/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::clib {
/// @brief allocates writer options over the given channel keys, starting at start,
/// with every other option at its default.
WriterOptions
new_untimed_writer_options(const int64_t start, const std::vector<uint32_t> &channels) {
    auto options = new_writer_options();
    EXPECT_EQ(
        synnax_writer_options_set_channels(
            options.get(),
            channels.data(),
            channels.size(),
            nullptr
        ),
        OK
    );
    EXPECT_EQ(synnax_writer_options_set_start(options.get(), start, nullptr), OK);
    EXPECT_EQ(
        synnax_writer_options_set_subject_name(options.get(), "clib_test", nullptr),
        OK
    );
    return options;
}

/// @brief allocates writer options as new_untimed_writer_options does, with one time
/// group of every channel, so a write gives its time as group 0.
WriterOptions
new_test_writer_options(const int64_t start, const std::vector<uint32_t> &channels) {
    auto options = new_untimed_writer_options(start, channels);
    const auto size = static_cast<uint32_t>(channels.size());
    EXPECT_EQ(
        synnax_writer_options_set_time_groups(
            options.get(),
            channels.data(),
            &size,
            1,
            nullptr
        ),
        OK
    );
    return options;
}

/// @brief opens a writer through the C ABI over the given channel keys, starting at
/// start, in the default persist+stream mode with absolute authority.
SynnaxWriter *open_test_writer(
    SynnaxClient *client,
    const int64_t start,
    const std::vector<uint32_t> &channels,
    SynnaxError *err
) {
    SynnaxWriter *writer = nullptr;
    synnax_writer_open(
        client,
        new_test_writer_options(start, channels).get(),
        &writer,
        err
    );
    return writer;
}

/// @brief encodes strings into the uint32-LE length-prefixed, channel-major buffer that
/// synnax_writer_write_strings expects.
std::vector<uint8_t> encode_strings(const std::vector<std::string> &strings) {
    std::vector<uint8_t> buf;
    for (const auto &s: strings) {
        const auto len = static_cast<uint32_t>(s.size());
        buf.push_back(static_cast<uint8_t>(len));
        buf.push_back(static_cast<uint8_t>(len >> 8));
        buf.push_back(static_cast<uint8_t>(len >> 16));
        buf.push_back(static_cast<uint8_t>(len >> 24));
        buf.insert(buf.end(), s.begin(), s.end());
    }
    return buf;
}

/// @brief writes a string buffer to a fresh writer and expects a validation error whose
/// message holds the given text.
void expect_string_write_rejected(
    const std::vector<uint8_t> &buffer,
    const std::string &message
) {
    auto cpp_client = new_test_client();
    auto data = ASSERT_NIL_P(cpp_client.channels.create(
        make_unique_channel_name("str_data"),
        x::telem::STRING_T
    ));

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;
    SynnaxWriter *writer = open_test_writer(
        client,
        x::telem::Timestamp::now().nanoseconds(),
        {data.key},
        &err
    );
    ASSERT_NE(writer, nullptr) << err.message;

    const uint32_t channels[] = {data.key};
    const int64_t timestamps[] = {x::telem::Timestamp::now().nanoseconds()};
    const int32_t code = synnax_writer_write_strings(
        writer,
        0,
        timestamps,
        channels,
        1,
        buffer.data(),
        buffer.size(),
        1,
        &err
    );
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_NE(std::strstr(err.message, message.c_str()), nullptr);

    synnax_writer_close(writer, &err);
    synnax_client_close(client);
}

template<typename T>
void accumulate_values(
    synnax::framer::Streamer &streamer,
    const synnax::channel::Key key,
    std::vector<T> &out,
    const size_t n
) {
    while (out.size() < n) {
        auto frame = ASSERT_NIL_P(streamer.read());
        for (size_t i = 0; i < frame.size(); i++) {
            if (frame.channels->at(i) != key) continue;
            const auto values = frame.series->at(i).values<T>();
            out.insert(out.end(), values.begin(), values.end());
        }
    }
}

/// @brief reads the times of the frames of streamer into out until it holds n.
void accumulate_times(
    synnax::framer::Streamer &streamer,
    std::vector<int64_t> &out,
    const size_t n
) {
    while (out.size() < n) {
        auto frame = ASSERT_NIL_P(streamer.read());
        ASSERT_NE(frame.times, nullptr);
        for (const auto &t: *frame.times) {
            const auto values = t.series.values<int64_t>();
            out.insert(out.end(), values.begin(), values.end());
        }
    }
}

void accumulate_strings(
    synnax::framer::Streamer &streamer,
    const synnax::channel::Key key,
    std::vector<std::string> &out,
    const size_t n
) {
    while (out.size() < n) {
        auto frame = ASSERT_NIL_P(streamer.read());
        for (size_t i = 0; i < frame.size(); i++) {
            if (frame.channels->at(i) != key) continue;
            const auto values = frame.series->at(i).strings();
            out.insert(out.end(), values.begin(), values.end());
        }
    }
}

/// @brief writes values to one float32 channel through the C ABI with the given buffer
/// size, sample count, and data type, and expects a validation error whose message
/// holds the given text.
void expect_fixed_write_rejected(
    const std::vector<float> &values,
    const size_t data_size,
    const size_t sample_count,
    const std::string &data_type,
    const std::string &message
) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;
    SynnaxWriter *writer = open_test_writer(
        client,
        x::telem::Timestamp::now().nanoseconds(),
        {data.key},
        &err
    );
    ASSERT_NE(writer, nullptr) << err.message;

    const uint32_t channels[] = {data.key};
    const int64_t timestamps[] = {x::telem::Timestamp::now().nanoseconds()};
    const int32_t code = synnax_writer_write(
        writer,
        0,
        timestamps,
        channels,
        1,
        values.data(),
        data_size,
        sample_count,
        data_type.c_str(),
        &err
    );
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_NE(std::strstr(err.message, message.c_str()), nullptr);

    synnax_writer_close(writer, &err);
    synnax_client_close(client);
}

/// @brief writes values to a new channel of data type dt through the C ABI, and expects
/// them to read back unchanged.
template<typename T>
void expect_fixed_round_trip(
    const x::telem::DataType &dt,
    const std::vector<T> &values
) {
    auto cpp_client = new_test_client();
    auto data = ASSERT_NIL_P(
        cpp_client.channels.create(make_unique_channel_name(dt.name()), dt)
    );
    auto streamer = ASSERT_NIL_P(cpp_client.telem.open_streamer(
        synnax::framer::StreamerConfig{std::vector{data.key}}
    ));

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto base = x::telem::Timestamp::now();
    std::vector<int64_t> timestamps;
    for (size_t i = 1; i <= values.size(); i++)
        timestamps.push_back(
            (base + x::telem::SECOND * static_cast<int64_t>(i)).nanoseconds()
        );

    SynnaxWriter
        *writer = open_test_writer(client, base.nanoseconds(), {data.key}, &err);
    ASSERT_NE(writer, nullptr) << err.message;

    const uint32_t channels[] = {data.key};
    ASSERT_EQ(
        synnax_writer_write(
            writer,
            0,
            timestamps.data(),
            channels,
            1,
            values.data(),
            values.size() * sizeof(T),
            values.size(),
            dt.name().c_str(),
            &err
        ),
        OK
    ) << err.message;
    ASSERT_EQ(synnax_writer_commit(writer, nullptr, &err), OK) << err.message;

    std::vector<T> received;
    accumulate_values<T>(streamer, data.key, received, values.size());
    EXPECT_EQ(received, values);

    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    ASSERT_NIL(streamer.close());
    synnax_client_close(client);
}

/// @brief reads frames until each of keys has accumulated at least n samples, grouping
/// the samples by their source channel so per-channel ordering can be asserted.
template<typename T>
void accumulate_values_by_channel(
    synnax::framer::Streamer &streamer,
    const std::vector<uint32_t> &keys,
    const size_t n,
    std::map<uint32_t, std::vector<T>> &out
) {
    for (const auto key: keys)
        out[key];
    bool complete = false;
    while (!complete) {
        auto frame = ASSERT_NIL_P(streamer.read());
        for (size_t i = 0; i < frame.size(); i++) {
            const auto it = out.find(frame.channels->at(i));
            if (it == out.end()) continue;
            const auto values = frame.series->at(i).values<T>();
            it->second.insert(it->second.end(), values.begin(), values.end());
        }
        complete = true;
        for (const auto key: keys)
            if (out[key].size() < n) complete = false;
    }
}

/// @brief the string analog of accumulate_values_by_channel.
void accumulate_strings_by_channel(
    synnax::framer::Streamer &streamer,
    const std::vector<uint32_t> &keys,
    const size_t n,
    std::map<uint32_t, std::vector<std::string>> &out
) {
    for (const auto key: keys)
        out[key];
    bool complete = false;
    while (!complete) {
        auto frame = ASSERT_NIL_P(streamer.read());
        for (size_t i = 0; i < frame.size(); i++) {
            const auto it = out.find(frame.channels->at(i));
            if (it == out.end()) continue;
            const auto values = frame.series->at(i).strings();
            it->second.insert(it->second.end(), values.begin(), values.end());
        }
        complete = true;
        for (const auto key: keys)
            if (out[key].size() < n) complete = false;
    }
}

/// @brief it should reject opening a writer with a null client.
TEST(ClibWriter, testOpenWithNullClientReturnsValidationError) {
    SynnaxError err;
    SynnaxWriter *writer = nullptr;
    const auto options = new_test_writer_options(0, {1});
    const int32_t code = synnax_writer_open(nullptr, options.get(), &writer, &err);
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_EQ(err.code, code);
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_EQ(writer, nullptr);
}

/// @brief it should reject opening a writer with null options.
TEST(ClibWriter, testOpenWithNullOptionsReturnsValidationError) {
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;
    SynnaxWriter *writer = nullptr;
    EXPECT_EQ(
        synnax_writer_open(client, nullptr, &writer, &err),
        SYNNAX_CODE_VALIDATION
    );
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_EQ(writer, nullptr);
    synnax_client_close(client);
}

/// @brief it should safely ignore a free of null writer options.
TEST(ClibWriterOptions, testFreeOnNullIsSafe) {
    synnax_writer_options_free(nullptr);
}

/// @brief it should reject a setter call on null writer options.
TEST(ClibWriterOptions, testSetOnNullOptionsReturnsValidationError) {
    SynnaxError err;
    EXPECT_EQ(
        synnax_writer_options_set_start(nullptr, 0, &err),
        SYNNAX_CODE_VALIDATION
    );
    EXPECT_STREQ(err.type, "sy.validation");
    const uint32_t group[] = {1};
    const uint32_t group_size = 1;
    EXPECT_EQ(
        synnax_writer_options_set_time_groups(nullptr, group, &group_size, 1, &err),
        SYNNAX_CODE_VALIDATION
    );
    EXPECT_EQ(
        synnax_writer_options_set_time_of(nullptr, 1, &err),
        SYNNAX_CODE_VALIDATION
    );
    EXPECT_EQ(
        synnax_writer_options_set_arrival_timed(nullptr, 1, &err),
        SYNNAX_CODE_VALIDATION
    );
}

/// @brief it should reject a writer mode outside SynnaxWriterMode.
TEST(ClibWriterOptions, testSetUnknownModeReturnsValidationError) {
    const auto options = new_writer_options();
    for (const int32_t mode: {-1, 4}) {
        SynnaxError err;
        EXPECT_EQ(
            synnax_writer_options_set_mode(options.get(), mode, &err),
            SYNNAX_CODE_VALIDATION
        );
        EXPECT_STREQ(err.type, "sy.validation");
    }
    for (const int32_t mode:
         {SYNNAX_WRITER_MODE_DEFAULT,
          SYNNAX_WRITER_MODE_PERSIST_STREAM,
          SYNNAX_WRITER_MODE_PERSIST,
          SYNNAX_WRITER_MODE_STREAM})
        EXPECT_EQ(synnax_writer_options_set_mode(options.get(), mode, nullptr), OK);
}

/// @brief it should reject NULL channels, authorities, or time group channels with a
/// nonzero count.
TEST(ClibWriterOptions, testSetNullArrayWithCountReturnsValidationError) {
    const auto options = new_writer_options();
    SynnaxError err;
    const uint32_t sizes[] = {2};
    EXPECT_EQ(
        synnax_writer_options_set_time_groups(options.get(), nullptr, sizes, 1, &err),
        SYNNAX_CODE_VALIDATION
    );
    EXPECT_STREQ(err.type, "sy.validation");
    const uint32_t keys[] = {1, 2};
    EXPECT_EQ(
        synnax_writer_options_set_time_groups(options.get(), keys, nullptr, 1, &err),
        SYNNAX_CODE_VALIDATION
    );
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_EQ(
        synnax_writer_options_set_channels(options.get(), nullptr, 2, &err),
        SYNNAX_CODE_VALIDATION
    );
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_EQ(
        synnax_writer_options_set_authorities(options.get(), nullptr, 1, &err),
        SYNNAX_CODE_VALIDATION
    );
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_EQ(synnax_writer_options_set_channels(options.get(), nullptr, 0, &err), OK);
    EXPECT_EQ(
        synnax_writer_options_set_authorities(options.get(), nullptr, 0, &err),
        OK
    );
}

/// @brief writes one float32 sample at ts to data, with its time as time group 0.
int32_t write_sample(
    SynnaxWriter *writer,
    const uint32_t data,
    const int64_t ts,
    SynnaxError *err
) {
    const int64_t timestamps[] = {ts};
    const uint32_t channels[] = {data};
    const float values[] = {1.0f};
    return synnax_writer_write(
        writer,
        0,
        timestamps,
        channels,
        1,
        values,
        sizeof(values),
        1,
        "float32",
        err
    );
}

/// @brief it should open each writer from one options handle as its own subject, so
/// the second writer fails when the first holds absolute control.
TEST(ClibWriter, testOpensEachWriterAsNewSubject) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;
    auto options = new_test_writer_options(
        x::telem::Timestamp::now().nanoseconds(),
        {data.key}
    );
    const uint8_t authorities[] = {255};
    ASSERT_EQ(
        synnax_writer_options_set_authorities(options.get(), authorities, 1, nullptr),
        OK
    );
    ASSERT_EQ(
        synnax_writer_options_set_err_on_unauthorized(options.get(), 1, nullptr),
        OK
    );
    ASSERT_EQ(synnax_writer_options_set_subject_group(options.get(), 7, nullptr), OK);
    SynnaxWriter *first = nullptr;
    ASSERT_EQ(synnax_writer_open(client, options.get(), &first, &err), OK)
        << err.message;
    SynnaxWriter *second = nullptr;
    EXPECT_EQ(
        synnax_writer_open(client, options.get(), &second, &err),
        SYNNAX_CODE_ERROR
    );
    EXPECT_EQ(second, nullptr);
    EXPECT_NE(std::strstr(err.type, "unauthorized"), nullptr);
    ASSERT_EQ(synnax_writer_close(first, &err), OK) << err.message;
    synnax_client_close(client);
}

/// @brief it should store nothing when auto commit is off and the writer closes
/// without a commit, so a later writer can open at the same start.
TEST(ClibWriter, testAutoCommitOffStoresNothingWithoutCommit) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;
    const int64_t start = x::telem::Timestamp::now().nanoseconds();
    const auto options = new_test_writer_options(start, {data.key});
    ASSERT_EQ(synnax_writer_options_set_auto_commit(options.get(), 0, nullptr), OK);
    for (int i = 0; i < 2; i++) {
        SynnaxWriter *writer = nullptr;
        ASSERT_EQ(synnax_writer_open(client, options.get(), &writer, &err), OK)
            << err.message;
        ASSERT_EQ(write_sample(writer, data.key, start, &err), OK) << err.message;
        ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    }
    synnax_client_close(client);
}

/// @brief it should keep auto commit on by default, as the C++ writer does, so a
/// writer that closes without a commit stores its writes and a later writer cannot
/// open at the same start.
TEST(ClibWriter, testAutoCommitIsOnByDefault) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;
    const int64_t start = x::telem::Timestamp::now().nanoseconds();
    const auto options = new_test_writer_options(start, {data.key});
    SynnaxWriter *writer = nullptr;
    ASSERT_EQ(synnax_writer_open(client, options.get(), &writer, &err), OK)
        << err.message;
    ASSERT_EQ(write_sample(writer, data.key, start, &err), OK) << err.message;
    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    SynnaxWriter *overlap = nullptr;
    EXPECT_EQ(
        synnax_writer_open(client, options.get(), &overlap, &err),
        SYNNAX_CODE_ERROR
    );
    EXPECT_EQ(overlap, nullptr);
    synnax_client_close(client);
}

/// @brief it should send an auto index persist interval of -1 to the Core, which
/// then makes every auto commit durable.
TEST(ClibWriter, testAutoIndexPersistIntervalOfMinusOneReachesCore) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;
    const int64_t start = x::telem::Timestamp::now().nanoseconds();
    const auto options = new_test_writer_options(start, {data.key});
    ASSERT_EQ(
        synnax_writer_options_set_auto_index_persist_interval(
            options.get(),
            -1,
            nullptr
        ),
        OK
    );
    SynnaxWriter *writer = nullptr;
    ASSERT_EQ(synnax_writer_open(client, options.get(), &writer, &err), OK)
        << err.message;
    ASSERT_EQ(write_sample(writer, data.key, start, &err), OK) << err.message;
    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    SynnaxWriter *overlap = nullptr;
    EXPECT_EQ(
        synnax_writer_open(client, options.get(), &overlap, &err),
        SYNNAX_CODE_ERROR
    );
    EXPECT_EQ(overlap, nullptr);
    synnax_client_close(client);
}

/// @brief it should reject a write on a null writer.
TEST(ClibWriter, testWriteWithNullWriterReturnsValidationError) {
    SynnaxError err;
    const uint32_t channels[] = {1};
    const float data[] = {1.0f};
    const int64_t timestamps[] = {1};
    const int32_t code = synnax_writer_write(
        nullptr,
        0,
        timestamps,
        channels,
        1,
        data,
        sizeof(data),
        1,
        "float32",
        &err
    );
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should reject a string write on a null writer.
TEST(ClibWriter, testWriteStringsWithNullWriterReturnsValidationError) {
    SynnaxError err;
    const uint32_t channels[] = {1};
    const auto buffer = encode_strings({"a"});
    EXPECT_EQ(
        synnax_writer_write_strings(
            nullptr,
            0,
            nullptr,
            channels,
            1,
            buffer.data(),
            buffer.size(),
            1,
            &err
        ),
        SYNNAX_CODE_VALIDATION
    );
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should reject a commit on a null writer.
TEST(ClibWriter, testCommitWithNullWriterReturnsValidationError) {
    SynnaxError err;
    int64_t end_ts = 0;
    EXPECT_EQ(synnax_writer_commit(nullptr, &end_ts, &err), SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should treat closing a null writer as a no-op success.
TEST(ClibWriter, testCloseWriterOnNullReturnsOk) {
    SynnaxError err;
    EXPECT_EQ(synnax_writer_close(nullptr, &err), OK);
}

/// @brief it should write fixed-width samples that read back unchanged.
TEST(ClibWriter, testWritesFixedWidthRoundTrip) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);
    auto streamer = ASSERT_NIL_P(cpp_client.telem.open_streamer(
        synnax::framer::StreamerConfig{std::vector{data.key}}
    ));

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto base = x::telem::Timestamp::now();
    std::vector<int64_t> timestamps;
    for (int i = 1; i <= 4; i++)
        timestamps.push_back((base + x::telem::SECOND * i).nanoseconds());
    const std::vector<float> values{1.5f, 2.5f, 3.5f, 4.5f};

    SynnaxWriter
        *writer = open_test_writer(client, base.nanoseconds(), {data.key}, &err);
    ASSERT_NE(writer, nullptr) << err.message;

    const uint32_t channels[] = {data.key};
    ASSERT_EQ(
        synnax_writer_write(
            writer,
            0,
            timestamps.data(),
            channels,
            1,
            values.data(),
            values.size() * sizeof(float),
            values.size(),
            "float32",
            &err
        ),
        OK
    ) << err.message;

    int64_t end_ts = 0;
    ASSERT_EQ(synnax_writer_commit(writer, &end_ts, &err), OK) << err.message;
    EXPECT_GT(end_ts, base.nanoseconds());

    std::vector<float> received;
    accumulate_values<float>(streamer, data.key, received, values.size());
    ASSERT_EQ(received.size(), values.size());
    for (size_t i = 0; i < values.size(); i++)
        EXPECT_FLOAT_EQ(received[i], values[i]);

    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    ASSERT_NIL(streamer.close());
    synnax_client_close(client);
}

/// @brief it should reject a fixed-width write with an unknown data type.
TEST(ClibWriter, testRejectsUnknownDataType) {
    expect_fixed_write_rejected(
        {1.0f},
        sizeof(float),
        1,
        "not_a_real_type",
        "unknown data type"
    );
}

/// @brief it should reject a fixed-width write whose data buffer size disagrees with
/// channel_count * sample_count * density.
TEST(ClibWriter, testRejectsDataBufferSizeMismatch) {
    expect_fixed_write_rejected(
        {1.0f, 2.0f, 3.0f},
        sizeof(float),
        3,
        "float32",
        "data buffer size"
    );
}

/// @brief it should reject a fixed-width write whose data buffer is larger than the
/// declared samples require.
TEST(ClibWriter, testRejectsDataBufferWithTrailingBytes) {
    expect_fixed_write_rejected(
        {1.0f, 2.0f, 3.0f, 4.0f},
        4 * sizeof(float),
        3,
        "float32",
        "data buffer size"
    );
}

/// @brief it should write string samples that read back unchanged.
TEST(ClibWriter, testWritesStringsRoundTrip) {
    auto cpp_client = new_test_client();
    auto data = ASSERT_NIL_P(cpp_client.channels.create(
        make_unique_channel_name("str_data"),
        x::telem::STRING_T
    ));
    auto streamer = ASSERT_NIL_P(cpp_client.telem.open_streamer(
        synnax::framer::StreamerConfig{std::vector{data.key}}
    ));

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto base = x::telem::Timestamp::now();
    std::vector<int64_t> timestamps;
    for (int i = 1; i <= 3; i++)
        timestamps.push_back((base + x::telem::SECOND * i).nanoseconds());
    const std::vector<std::string> values{"alpha", "beta", "gamma"};
    const auto buffer = encode_strings(values);

    SynnaxWriter
        *writer = open_test_writer(client, base.nanoseconds(), {data.key}, &err);
    ASSERT_NE(writer, nullptr) << err.message;

    const uint32_t channels[] = {data.key};
    ASSERT_EQ(
        synnax_writer_write_strings(
            writer,
            0,
            timestamps.data(),
            channels,
            1,
            buffer.data(),
            buffer.size(),
            values.size(),
            &err
        ),
        OK
    ) << err.message;
    ASSERT_EQ(synnax_writer_commit(writer, nullptr, &err), OK) << err.message;

    std::vector<std::string> received;
    accumulate_strings(streamer, data.key, received, values.size());
    ASSERT_EQ(received.size(), values.size());
    for (size_t i = 0; i < values.size(); i++)
        EXPECT_EQ(received[i], values[i]);

    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    ASSERT_NIL(streamer.close());
    synnax_client_close(client);
}

/// @brief it should reject a string buffer too small to hold a length prefix.
TEST(ClibWriter, testRejectsStringBufferTooSmallForLengthPrefix) {
    expect_string_write_rejected(std::vector<uint8_t>{0x01, 0x02}, "length prefix");
}

/// @brief it should reject a string buffer too small to hold a declared payload.
TEST(ClibWriter, testRejectsStringBufferTooSmallForPayload) {
    expect_string_write_rejected(
        std::vector<uint8_t>{100, 0, 0, 0, 'a', 'b', 'c'},
        "payload"
    );
}

/// @brief it should reject a string buffer with bytes left over after the declared
/// sample count.
TEST(ClibWriter, testRejectsTrailingBytesAfterDeclaredSamples) {
    expect_string_write_rejected(encode_strings({"a", "b"}), "trailing bytes");
}

/// @brief it should pack and write multiple channels (channel-major) so that each
/// channel reads back its own samples.
TEST(ClibWriter, testWritesMultiChannelFixedWidthRoundTrip) {
    auto cpp_client = new_test_client();
    auto data1 = ASSERT_NIL_P(cpp_client.channels.create(
        make_unique_channel_name("data1"),
        x::telem::FLOAT32_T
    ));
    auto data2 = ASSERT_NIL_P(cpp_client.channels.create(
        make_unique_channel_name("data2"),
        x::telem::FLOAT32_T
    ));
    auto streamer = ASSERT_NIL_P(cpp_client.telem.open_streamer(
        synnax::framer::StreamerConfig{std::vector{data1.key, data2.key}}
    ));

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto base = x::telem::Timestamp::now();
    std::vector<int64_t> timestamps;
    for (int i = 1; i <= 3; i++)
        timestamps.push_back((base + x::telem::SECOND * i).nanoseconds());
    const std::vector<float> ch1{1.5f, 2.5f, 3.5f};
    const std::vector<float> ch2{10.5f, 20.5f, 30.5f};
    std::vector<float> packed(ch1);
    packed.insert(packed.end(), ch2.begin(), ch2.end());

    SynnaxWriter *writer = open_test_writer(
        client,
        base.nanoseconds(),
        {data1.key, data2.key},
        &err
    );
    ASSERT_NE(writer, nullptr) << err.message;

    const uint32_t channels[] = {data1.key, data2.key};
    ASSERT_EQ(
        synnax_writer_write(
            writer,
            0,
            timestamps.data(),
            channels,
            2,
            packed.data(),
            packed.size() * sizeof(float),
            3,
            "float32",
            &err
        ),
        OK
    ) << err.message;
    ASSERT_EQ(synnax_writer_commit(writer, nullptr, &err), OK) << err.message;

    std::map<uint32_t, std::vector<float>> received;
    accumulate_values_by_channel<float>(streamer, {data1.key, data2.key}, 3, received);
    EXPECT_EQ(received[data1.key], ch1);
    EXPECT_EQ(received[data2.key], ch2);

    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    ASSERT_NIL(streamer.close());
    synnax_client_close(client);
}

/// @brief it should write an 8-byte-wide (int64) channel that reads back unchanged.
TEST(ClibWriter, testWritesInt64RoundTrip) {
    expect_fixed_round_trip<int64_t>(
        x::telem::INT64_T,
        {-9000000000LL, 0, 9000000000LL}
    );
}

/// @brief it should write a 1-byte-wide (uint8) channel that reads back unchanged.
TEST(ClibWriter, testWritesUint8RoundTrip) {
    expect_fixed_round_trip<uint8_t>(x::telem::UINT8_T, {0, 127, 255});
}

/// @brief it should slice a multi-channel string buffer so each channel reads back its
/// own samples.
TEST(ClibWriter, testWritesMultiChannelStringsRoundTrip) {
    auto cpp_client = new_test_client();
    auto data1 = ASSERT_NIL_P(
        cpp_client.channels.create(make_unique_channel_name("str1"), x::telem::STRING_T)
    );
    auto data2 = ASSERT_NIL_P(
        cpp_client.channels.create(make_unique_channel_name("str2"), x::telem::STRING_T)
    );
    auto streamer = ASSERT_NIL_P(cpp_client.telem.open_streamer(
        synnax::framer::StreamerConfig{std::vector{data1.key, data2.key}}
    ));

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto base = x::telem::Timestamp::now();
    std::vector<int64_t> timestamps;
    for (int i = 1; i <= 2; i++)
        timestamps.push_back((base + x::telem::SECOND * i).nanoseconds());
    const std::vector<std::string> ch1{"alpha", "beta"};
    const std::vector<std::string> ch2{"gamma", "delta"};
    std::vector<std::string> all(ch1);
    all.insert(all.end(), ch2.begin(), ch2.end());
    const auto buffer = encode_strings(all);

    SynnaxWriter *writer = open_test_writer(
        client,
        base.nanoseconds(),
        {data1.key, data2.key},
        &err
    );
    ASSERT_NE(writer, nullptr) << err.message;

    const uint32_t channels[] = {data1.key, data2.key};
    ASSERT_EQ(
        synnax_writer_write_strings(
            writer,
            0,
            timestamps.data(),
            channels,
            2,
            buffer.data(),
            buffer.size(),
            2,
            &err
        ),
        OK
    ) << err.message;
    ASSERT_EQ(synnax_writer_commit(writer, nullptr, &err), OK) << err.message;

    std::map<uint32_t, std::vector<std::string>> received;
    accumulate_strings_by_channel(streamer, {data1.key, data2.key}, 2, received);
    EXPECT_EQ(received[data1.key], ch1);
    EXPECT_EQ(received[data2.key], ch2);

    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    ASSERT_NIL(streamer.close());
    synnax_client_close(client);
}

/// @brief it should report a not-found error when opening a writer on a channel that
/// does not exist.
TEST(ClibWriter, testRejectsOpenWriterOnNonexistentChannel) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    SynnaxWriter *writer = open_test_writer(
        client,
        x::telem::Timestamp::now().nanoseconds(),
        {data.key, 4000000000u},
        &err
    );
    EXPECT_EQ(writer, nullptr);
    EXPECT_EQ(err.code, SYNNAX_CODE_ERROR);
    EXPECT_NE(std::strstr(err.type, "not_found"), nullptr);

    synnax_client_close(client);
}

/// @brief it should let the Core stamp a write that holds no time when the writer is
/// arrival timed.
TEST(ClibWriter, testArrivalTimedStampsAWriteWithNullTimestamps) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);
    auto data_streamer = ASSERT_NIL_P(cpp_client.telem.open_streamer(
        synnax::framer::StreamerConfig{std::vector{data.key}}
    ));
    auto time_streamer = ASSERT_NIL_P(cpp_client.telem.open_streamer(
        synnax::framer::StreamerConfig{std::vector{data.key}}
    ));

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto options = new_untimed_writer_options(0, {data.key});
    ASSERT_EQ(synnax_writer_options_set_arrival_timed(options.get(), 1, nullptr), OK);
    SynnaxWriter *writer = nullptr;
    ASSERT_EQ(synnax_writer_open(client, options.get(), &writer, &err), OK)
        << err.message;

    const std::vector<float> values{7.5f, 8.5f, 9.5f};
    const uint32_t channels[] = {data.key};
    ASSERT_EQ(
        synnax_writer_write(
            writer,
            0,
            nullptr,
            channels,
            1,
            values.data(),
            values.size() * sizeof(float),
            values.size(),
            "float32",
            &err
        ),
        OK
    ) << err.message;
    ASSERT_EQ(synnax_writer_commit(writer, nullptr, &err), OK) << err.message;

    std::vector<float> received;
    accumulate_values<float>(data_streamer, data.key, received, values.size());
    EXPECT_EQ(received, values);
    std::vector<int64_t> stamps;
    accumulate_times(time_streamer, stamps, values.size());
    ASSERT_EQ(stamps.size(), values.size());
    EXPECT_LT(stamps[0], stamps[1]);
    EXPECT_LT(stamps[1], stamps[2]);

    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    ASSERT_NIL(data_streamer.close());
    ASSERT_NIL(time_streamer.close());
    synnax_client_close(client);
}

/// @brief it should refuse a write that holds time when the writer is arrival timed.
TEST(ClibWriter, testArrivalTimedRefusesAWriteWithTime) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto options = new_test_writer_options(0, {data.key});
    ASSERT_EQ(synnax_writer_options_set_arrival_timed(options.get(), 1, nullptr), OK);
    SynnaxWriter *writer = nullptr;
    ASSERT_EQ(synnax_writer_open(client, options.get(), &writer, &err), OK)
        << err.message;

    ASSERT_EQ(
        write_sample(writer, data.key, x::telem::Timestamp::now().nanoseconds(), &err),
        OK
    ) << err.message;
    EXPECT_EQ(synnax_writer_commit(writer, nullptr, &err), SYNNAX_CODE_ERROR);
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_NE(std::strstr(err.message, "takes its time on arrival"), nullptr)
        << err.message;

    synnax_writer_close(writer, &err);
    synnax_client_close(client);
}

/// @brief it should give the time of a write to the group that the write names by
/// position.
TEST(ClibWriter, testWritesTheTimeOfTheNamedGroup) {
    auto cpp_client = new_test_client();
    const auto data_a = create_stored_channel(cpp_client);
    const auto data_b = create_stored_channel(cpp_client);
    auto streamer = ASSERT_NIL_P(cpp_client.telem.open_streamer(
        synnax::framer::StreamerConfig{std::vector{data_b.key}}
    ));

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto start = x::telem::Timestamp::now();
    const auto options = new_untimed_writer_options(
        start.nanoseconds(),
        {data_a.key, data_b.key}
    );
    const uint32_t grouped[] = {data_a.key, data_b.key};
    const uint32_t group_sizes[] = {1, 1};
    ASSERT_EQ(
        synnax_writer_options_set_time_groups(
            options.get(),
            grouped,
            group_sizes,
            2,
            &err
        ),
        OK
    );
    SynnaxWriter *writer = nullptr;
    ASSERT_EQ(synnax_writer_open(client, options.get(), &writer, &err), OK)
        << err.message;

    const std::vector<int64_t> timestamps{
        (start + x::telem::SECOND).nanoseconds(),
        (start + x::telem::SECOND * 2).nanoseconds(),
    };
    const std::vector<float> values{1.5f, 2.5f};
    const uint32_t channels[] = {data_b.key};
    ASSERT_EQ(
        synnax_writer_write(
            writer,
            1,
            timestamps.data(),
            channels,
            1,
            values.data(),
            values.size() * sizeof(float),
            values.size(),
            "float32",
            &err
        ),
        OK
    ) << err.message;
    ASSERT_EQ(synnax_writer_commit(writer, nullptr, &err), OK) << err.message;

    std::vector<int64_t> stamps;
    accumulate_times(streamer, stamps, timestamps.size());
    EXPECT_EQ(stamps, timestamps);

    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    ASSERT_NIL(streamer.close());
    synnax_client_close(client);
}

/// @brief it should refuse a write that names a group the writer does not have.
TEST(ClibWriter, testRejectsTimeOfAnUnknownGroup) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;
    SynnaxWriter *writer = open_test_writer(
        client,
        x::telem::Timestamp::now().nanoseconds(),
        {data.key},
        &err
    );
    ASSERT_NE(writer, nullptr) << err.message;

    const int64_t timestamps[] = {x::telem::Timestamp::now().nanoseconds()};
    const uint32_t channels[] = {data.key};
    const float values[] = {1.0f};
    EXPECT_EQ(
        synnax_writer_write(
            writer,
            1,
            timestamps,
            channels,
            1,
            values,
            sizeof(values),
            1,
            "float32",
            &err
        ),
        SYNNAX_CODE_ERROR
    );
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_NE(std::strstr(err.message, "time group 1"), nullptr) << err.message;

    synnax_writer_close(writer, &err);
    synnax_client_close(client);
}

/// @brief it should replace the time groups when the options set them again, so a
/// caller that runs its setup again on the same options keeps one copy of each group.
TEST(ClibWriter, testSetTimeGroupsAgainReplacesThem) {
    auto cpp_client = new_test_client();
    const auto data = create_stored_channel(cpp_client);

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;
    const auto options = new_untimed_writer_options(
        x::telem::Timestamp::now().nanoseconds(),
        {data.key}
    );
    const uint32_t keys[] = {data.key, data.key};
    const uint32_t two[] = {1, 1};
    ASSERT_EQ(
        synnax_writer_options_set_time_groups(options.get(), keys, two, 2, &err),
        OK
    );
    const uint32_t one[] = {1};
    ASSERT_EQ(
        synnax_writer_options_set_time_groups(options.get(), keys, one, 1, &err),
        OK
    );
    SynnaxWriter *writer = nullptr;
    ASSERT_EQ(synnax_writer_open(client, options.get(), &writer, &err), OK)
        << err.message;

    const int64_t timestamps[] = {x::telem::Timestamp::now().nanoseconds()};
    const float values[] = {1.0f};
    EXPECT_EQ(
        synnax_writer_write(
            writer,
            1,
            timestamps,
            keys,
            1,
            values,
            sizeof(values),
            1,
            "float32",
            &err
        ),
        SYNNAX_CODE_ERROR
    );
    EXPECT_NE(std::strstr(err.message, "1 time group"), nullptr) << err.message;

    synnax_writer_close(writer, &err);
    synnax_client_close(client);
}

/// @returns a data channel, and its source, which holds three samples a second apart
/// from start.
std::pair<synnax::channel::Channel, synnax::channel::Channel>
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

/// @brief it should write samples at the stored samples of time_of with the timestamps
/// of the write, as group 0.
TEST(ClibWriter, testTimeOfWritesAtTheTimesOfItsSource) {
    auto cpp_client = new_test_client();
    const auto start = x::telem::Timestamp::now();
    auto [data, source] = create_time_of_pair(cpp_client, start);
    auto streamer = ASSERT_NIL_P(cpp_client.telem.open_streamer(
        synnax::framer::StreamerConfig{std::vector{data.key}}
    ));

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto options = new_untimed_writer_options(start.nanoseconds(), {data.key});
    ASSERT_EQ(
        synnax_writer_options_set_time_of(options.get(), source.key, nullptr),
        OK
    );
    SynnaxWriter *writer = nullptr;
    ASSERT_EQ(synnax_writer_open(client, options.get(), &writer, &err), OK)
        << err.message;
    const std::vector<int64_t> timestamps{
        start.nanoseconds(),
        (start + x::telem::SECOND).nanoseconds(),
    };
    const std::vector<float> values{1.5f, 2.5f};
    const uint32_t channels[] = {data.key};
    ASSERT_EQ(
        synnax_writer_write(
            writer,
            0,
            timestamps.data(),
            channels,
            1,
            values.data(),
            values.size() * sizeof(float),
            values.size(),
            "float32",
            &err
        ),
        OK
    ) << err.message;
    // A refused write shows here, before the read of the streamer waits for it.
    ASSERT_EQ(synnax_writer_commit(writer, nullptr, &err), OK) << err.message;
    std::vector<int64_t> stamps;
    accumulate_times(streamer, stamps, timestamps.size());
    EXPECT_EQ(stamps, timestamps);

    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;
    ASSERT_NIL(streamer.close());
    synnax_client_close(client);
}

/// @brief it should refuse a writer whose time_of start is not a sample of the source,
/// with a validation error on time_of.
TEST(ClibWriter, testTimeOfRefusesAStartBetweenTheSamplesOfItsSource) {
    auto cpp_client = new_test_client();
    const auto start = x::telem::Timestamp::now();
    auto [data, source] = create_time_of_pair(cpp_client, start);

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const auto options = new_untimed_writer_options(
        (start + x::telem::MILLISECOND * 500).nanoseconds(),
        {data.key}
    );
    ASSERT_EQ(
        synnax_writer_options_set_time_of(options.get(), source.key, nullptr),
        OK
    );
    SynnaxWriter *writer = nullptr;
    EXPECT_EQ(
        synnax_writer_open(client, options.get(), &writer, &err),
        SYNNAX_CODE_ERROR
    );
    EXPECT_EQ(writer, nullptr);
    EXPECT_NE(std::strstr(err.type, "sy.validation"), nullptr) << err.type;
    EXPECT_NE(std::strstr(err.message, "time_of"), nullptr) << err.message;

    synnax_client_close(client);
}
}
