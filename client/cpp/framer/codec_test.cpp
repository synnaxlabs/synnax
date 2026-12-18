// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <fstream>
#include <functional>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

#include "gmock/gmock.h"
#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/framer/framer.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::framer {
/// @brief encodes frame with a codec of channels and data_types, and expects the decode
/// to equal frame.
void assert_round_trip(
    const std::vector<channel::Key> &channels,
    const std::vector<x::telem::DataType> &data_types,
    const x::telem::Frame &frame
) {
    Codec codec(channels, data_types);
    std::vector<uint8_t> encoded;
    ASSERT_NIL(codec.encode(frame, encoded));
    const auto decoded = ASSERT_NIL_P(codec.decode(encoded));
    assert_frames_equal(frame, decoded);
}

x::telem::Frame create_test_frame() {
    auto frame = x::telem::Frame(3);
    auto s1 = x::telem::Series(std::vector{1.0f, 2.0f, 3.0f});
    s1.alignment = x::telem::Alignment(10);
    s1.time_range = {x::telem::Timestamp(1000), x::telem::Timestamp(2000)};
    frame.emplace(65537, std::move(s1));

    auto s2 = x::telem::Series(std::vector{4.0, 5.0, 6.0});
    s2.alignment = x::telem::Alignment(20);
    s2.time_range = {x::telem::Timestamp(1000), x::telem::Timestamp(2000)};
    frame.emplace(65538, std::move(s2));

    auto s3 = x::telem::Series(std::vector{7, 8, 9});
    s3.alignment = x::telem::Alignment(30);
    s3.time_range = {x::telem::Timestamp(1500), x::telem::Timestamp(2500)};
    frame.emplace(65539, std::move(s3));

    return frame;
}

/// @returns a frame that holds a float32 series of each entry of values, under keys
/// that count up from 65537. Each series has the time range tr and the given alignment.
x::telem::Frame create_float_frame(
    const std::vector<std::vector<float>> &values,
    const x::telem::TimeRange &tr,
    const x::telem::Alignment alignment
) {
    auto frame = x::telem::Frame(values.size());
    for (size_t i = 0; i < values.size(); i++) {
        auto series = x::telem::Series(values[i]);
        series.alignment = alignment;
        series.time_range = tr;
        frame.emplace(65537 + i, std::move(series));
    }
    return frame;
}

x::telem::Frame create_equal_properties_frame() {
    return create_float_frame(
        {{1.0f, 2.0f, 3.0f}, {4.0f, 5.0f, 6.0f}, {7.0f, 8.0f, 9.0f}},
        x::telem::TimeRange{x::telem::Timestamp(1000), x::telem::Timestamp(2000)},
        x::telem::Alignment(10)
    );
}

x::telem::Frame create_zero_properties_frame() {
    return create_float_frame(
        {{1.0f, 2.0f, 3.0f}, {4.0f, 5.0f, 6.0f}, {7.0f, 8.0f, 9.0f}},
        x::telem::TimeRange{x::telem::Timestamp(0), x::telem::Timestamp(0)},
        x::telem::Alignment(0)
    );
}

x::telem::Frame create_diff_lengths_frame() {
    return create_float_frame(
        {{1.0f, 2.0f, 3.0f}, {4.0f, 5.0f, 6.0f, 7.0f}, {7.0f, 8.0f}},
        x::telem::TimeRange{x::telem::Timestamp(1000), x::telem::Timestamp(2000)},
        x::telem::Alignment(10)
    );
}

x::telem::Frame create_large_equal_frame() {
    return create_float_frame(
        std::vector(500, std::vector{1.0f, 2.0f, 3.0f}),
        x::telem::TimeRange{x::telem::Timestamp(1000), x::telem::Timestamp(2000)},
        x::telem::Alignment(10)
    );
}

/// @brief it should decode the frames of channels that it never retrieved after
/// update_decode_only, and throw on an encode while that state is the newest.
TEST(CodecTests, UpdateDecodeOnly) {
    const auto frame = create_float_frame(
        {{1.0f, 2.0f}, {3.0f, 4.0f}},
        {x::telem::Timestamp(1000), x::telem::Timestamp(2000)},
        x::telem::Alignment(10)
    );
    Codec encoder({65537, 65538}, {x::telem::FLOAT32_T, x::telem::FLOAT32_T});
    Codec decoder;
    decoder.update_decode_only({65538, 65537, 65538});
    for (int i = 0; i < 2; i++) {
        std::vector<uint8_t> encoded;
        ASSERT_NIL(encoder.encode(frame, encoded));
        const auto decoded = ASSERT_NIL_P(decoder.decode(encoded));
        assert_frames_equal(frame, decoded);
    }
    std::vector<uint8_t> encoded;
    EXPECT_THAT(
        [&] { static_cast<void>(decoder.encode(frame, encoded)); },
        ::testing::ThrowsMessage<std::runtime_error>(
            ::testing::HasSubstr("decode-only state")
        )
    );
}

/// @brief it should leave the codec unchanged on update_decode_only with no channels.
TEST(CodecTests, UpdateDecodeOnlyNoChannels) {
    Codec codec;
    codec.update_decode_only({});
    std::vector<uint8_t> encoded;
    EXPECT_THAT(
        [&] { static_cast<void>(codec.encode(x::telem::Frame(), encoded)); },
        ::testing::ThrowsMessage<std::runtime_error>(
            ::testing::HasSubstr("codec is uninitialized")
        )
    );
}

/// @brief it should correctly encode and decode codec flags.
TEST(CodecTests, FlagsEncodingDecoding) {
    CodecFlags flags;
    flags.equal_lens = true;
    flags.equal_time_ranges = false;
    flags.time_ranges_zero = false;
    flags.all_channels_present = true;
    flags.equal_alignments = true;
    flags.zero_alignments = false;
    flags.multiples_present = true;
    flags.extended = true;

    const uint8_t encoded = flags.encode();
    const CodecFlags decoded = CodecFlags::decode(encoded);

    ASSERT_EQ(decoded.equal_lens, flags.equal_lens);
    ASSERT_EQ(decoded.equal_time_ranges, flags.equal_time_ranges);
    ASSERT_EQ(decoded.time_ranges_zero, flags.time_ranges_zero);
    ASSERT_EQ(decoded.all_channels_present, flags.all_channels_present);
    ASSERT_EQ(decoded.equal_alignments, flags.equal_alignments);
    ASSERT_EQ(decoded.zero_alignments, flags.zero_alignments);
    ASSERT_EQ(decoded.multiples_present, flags.multiples_present);
    ASSERT_EQ(decoded.extended, flags.extended);
}

/// @brief it should carry the alignment multiple of each series.
TEST(CodecTests, AlignmentMultiples) {
    const std::vector<channel::Key> channels = {1, 2};
    const std::vector data_types = {x::telem::UINT8_T, x::telem::UINT8_T};
    std::vector<uint8_t> encoded;
    Codec codec(channels, data_types);
    auto downsampled = x::telem::Series(std::vector<uint8_t>{1, 2});
    downsampled.alignment = x::telem::Alignment(3, 4);
    downsampled.alignment_multiple = 2;
    auto plain = x::telem::Series(std::vector<uint8_t>{3, 4});
    plain.alignment = x::telem::Alignment(3, 4);
    x::telem::Frame frame(2);
    frame.emplace(1, std::move(downsampled));
    frame.emplace(2, std::move(plain));
    ASSERT_NIL(codec.encode(frame, encoded));
    ASSERT_TRUE(x::binary::get_bit(encoded[0], FlagPosition::MultiplesPresent));
    const auto decoded = ASSERT_NIL_P(codec.decode(encoded));
    ASSERT_EQ(decoded.at<uint8_t>(1, 1), 2);
    ASSERT_EQ(decoded.series->at(0).alignment, x::telem::Alignment(3, 4));
    ASSERT_EQ(decoded.series->at(0).alignment_multiple, 2);
    ASSERT_EQ(decoded.series->at(1).alignment_multiple, 0);
    ASSERT_EQ(decoded.at<uint8_t>(2, 0), 3);
}

/// @brief it should set the extended bit, which shipped decoders reject, in the first
/// frame of a state.
TEST(CodecTests, FirstFrameSetsExtendedFlag) {
    const std::vector<channel::Key> channels = {1};
    const std::vector data_types = {x::telem::UINT8_T};
    std::vector<uint8_t> encoded;
    Codec codec(channels, data_types);
    ASSERT_NIL(codec.encode(
        x::telem::Frame(1, x::telem::Series(std::vector<uint8_t>{1, 2})),
        encoded
    ));
    ASSERT_TRUE(x::binary::get_bit(encoded[0], FlagPosition::Extended));
}

/// @brief it should encode and decode a frame with various data types and properties.
TEST(CodecTests, EncodeDecodeVariedFrame) {
    const auto original_frame = create_test_frame();
    const std::vector data_types = {
        x::telem::FLOAT32_T,
        x::telem::FLOAT64_T,
        x::telem::INT32_T
    };
    const std::vector<channel::Key> channels = {65537, 65538, 65539};
    assert_round_trip(channels, data_types, original_frame);
}

/// @brief it should correctly decode and encode a frame with only one channel present.
TEST(CodecTests, OnlyOneChannelPresent) {
    const std::vector<channel::Key> channels = {1, 2, 3, 4, 5};
    const std::vector data_types = {
        x::telem::UINT8_T,
        x::telem::UINT8_T,
        x::telem::UINT8_T,
        x::telem::UINT8_T,
        x::telem::UINT8_T
    };
    auto frame = x::telem::Frame(
        3,
        x::telem::Series(std::vector<uint8_t>{1, 2, 3, 4, 5})
    );
    assert_round_trip(channels, data_types, frame);
}

/// @brief it should round-trip a frame that repeats one key of a two-channel codec.
TEST(CodecTests, RepeatedKeyFrame) {
    const std::vector<channel::Key> channels = {1, 2};
    const std::vector data_types = {x::telem::UINT8_T, x::telem::UINT8_T};
    auto frame = x::telem::Frame(2);
    frame.emplace(1, x::telem::Series(std::vector<uint8_t>{1, 2}));
    frame.emplace(1, x::telem::Series(std::vector<uint8_t>{3, 4}));
    std::vector<uint8_t> encoded;
    Codec codec(channels, data_types);
    ASSERT_NIL(codec.encode(frame, encoded));
    const x::telem::Frame decoded = ASSERT_NIL_P(codec.decode(encoded));
    ASSERT_EQ(decoded.size(), 2);
    ASSERT_EQ(decoded.channels->at(0), 1);
    ASSERT_EQ(decoded.channels->at(1), 1);
}

/// @brief it should correctly round-trip a BoolT series of one sample.
TEST(CodecTests, BoolSingleSample) {
    const std::vector<channel::Key> channels = {1};
    const std::vector data_types = {x::telem::BOOLEAN_T};
    uint8_t one = 1;
    auto frame = x::telem::Frame(1, x::telem::Series(&one, 1, x::telem::BOOLEAN_T));
    assert_round_trip(channels, data_types, frame);
}

/// @brief it should correctly round-trip a BoolT series at an exact byte boundary.
TEST(CodecTests, BoolExactByteBoundary) {
    const std::vector<channel::Key> channels = {1};
    const std::vector data_types = {x::telem::BOOLEAN_T};
    const std::vector<uint8_t> samples = {1, 0, 1, 0, 1, 0, 1, 0};
    auto frame = x::telem::Frame(
        1,
        x::telem::Series(samples.data(), samples.size(), x::telem::BOOLEAN_T)
    );
    assert_round_trip(channels, data_types, frame);
}

/// @brief it should correctly round-trip a BoolT series one sample past a byte
/// boundary, exercising partial-last-byte handling.
TEST(CodecTests, BoolOnePastByteBoundary) {
    const std::vector<channel::Key> channels = {1};
    const std::vector data_types = {x::telem::BOOLEAN_T};
    const std::vector<uint8_t> samples = {1, 0, 1, 0, 1, 0, 1, 0, 1};
    auto frame = x::telem::Frame(
        1,
        x::telem::Series(samples.data(), samples.size(), x::telem::BOOLEAN_T)
    );
    assert_round_trip(channels, data_types, frame);
}

/// @brief it should correctly round-trip a BoolT series mixed with other types.
TEST(CodecTests, BoolMixedWithOtherTypes) {
    const std::vector<channel::Key> channels = {1, 2, 3};
    const std::vector data_types = {
        x::telem::BOOLEAN_T,
        x::telem::FLOAT32_T,
        x::telem::UINT8_T
    };
    const std::vector<uint8_t> bool_samples = {1, 0, 1};
    x::telem::Frame frame;
    frame.reserve(3);
    frame.emplace(
        1,
        x::telem::Series(bool_samples.data(), bool_samples.size(), x::telem::BOOLEAN_T)
    );
    frame.emplace(2, x::telem::Series(std::vector<float>{1.5f, 2.5f, 3.5f}));
    frame.emplace(3, x::telem::Series(std::vector<uint8_t>{7, 8, 9}));
    assert_round_trip(channels, data_types, frame);
}

/// @brief it should encode and decode a frame with equal properties.
TEST(CodecTests, EncodeDecodeEqualPropertiesFrame) {
    const auto original_frame = create_equal_properties_frame();
    const std::vector data_types = {
        x::telem::FLOAT32_T,
        x::telem::FLOAT32_T,
        x::telem::FLOAT32_T
    };
    const std::vector<channel::Key> channels = {65537, 65538, 65539};
    assert_round_trip(channels, data_types, original_frame);
}

/// @brief it should encode and decode a frame with zero properties using optimized
/// encoding.
TEST(CodecTests, EncodeDecodeZeroPropertiesFrame) {
    const auto original_frame = create_zero_properties_frame();
    const std::vector data_types = {
        x::telem::FLOAT32_T,
        x::telem::FLOAT32_T,
        x::telem::FLOAT32_T
    };
    const std::vector<channel::Key> channels = {65537, 65538, 65539};
    assert_round_trip(channels, data_types, original_frame);
}

/// @brief it should encode and decode a frame with different length series.
TEST(CodecTests, EncodeDecodeDifferentLengthsFrame) {
    const auto original_frame = create_diff_lengths_frame();
    const std::vector data_types = {
        x::telem::FLOAT32_T,
        x::telem::FLOAT32_T,
        x::telem::FLOAT32_T
    };
    const std::vector<channel::Key> channels = {65537, 65538, 65539};
    assert_round_trip(channels, data_types, original_frame);
}

/// @brief it should encode and decode a frame with a subset of channels.
TEST(CodecTests, EncodeDecodeChannelSubset) {
    const auto original_frame = create_test_frame();
    const std::vector data_types = {
        x::telem::FLOAT32_T,
        x::telem::FLOAT64_T,
        x::telem::INT32_T,
        x::telem::FLOAT32_T
    };
    const std::vector<channel::Key> channels = {65537, 65538, 65539, 65540};
    assert_round_trip(channels, data_types, original_frame);
}

/// @brief it should handle a large frame to ensure robustness.
TEST(CodecTests, LargeFrame) {
    auto frame = x::telem::Frame(1);
    std::vector large_data(100000, 3.14159f);
    auto large_series = x::telem::Series(large_data);
    large_series.time_range = {x::telem::Timestamp(1000), x::telem::Timestamp(2000)};
    large_series.alignment = x::telem::Alignment(42);
    frame.emplace(65537, std::move(large_series));
    const std::vector data_types = {x::telem::FLOAT32_T};
    std::vector<channel::Key> channels = {65537};
    assert_round_trip(channels, data_types, frame);
}

/// @brief it should carry a series of another data type with a type override.
TEST(CodecTests, EncodeMismatchedDataType) {
    const std::vector data_types = {x::telem::FLOAT32_T};
    const std::vector<channel::Key> channels = {65537};
    Codec codec(channels, data_types);
    auto frame = x::telem::Frame(1);
    frame.emplace(65537, x::telem::Series(std::vector{1, 2, 3}));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(codec.encode(frame, encoded));
    const auto decoded = ASSERT_NIL_P(codec.decode(encoded));
    ASSERT_EQ(decoded.series->at(0).data_type(), x::telem::INT32_T);
    ASSERT_EQ(decoded.series->at(0).values<int32_t>(), std::vector<int32_t>({1, 2, 3}));
}

/// @brief it should accept an int64 series for a timestamp channel, mirroring the
/// Int64T <-> TimestampT equivalence applied by the server-side writer validator
/// and frame codec.
TEST(CodecTests, EncodeInt64SeriesForTimestampChannel) {
    const std::vector data_types = {x::telem::TIMESTAMP_T};
    const std::vector<channel::Key> channels = {65537};
    Codec codec(channels, data_types);

    auto frame = x::telem::Frame(1);
    auto series = x::telem::Series(std::vector<int64_t>{1778020940471336961LL});
    series.time_range = {x::telem::Timestamp(1000), x::telem::Timestamp(2000)};
    series.alignment = x::telem::Alignment(10);
    frame.emplace(65537, std::move(series));

    std::vector<uint8_t> encoded;
    ASSERT_NIL(codec.encode(frame, encoded));
    ASSERT_FALSE(encoded.empty());
}

/// @brief it should accept a timestamp series for an int64 channel, mirroring the
/// Int64T <-> TimestampT equivalence applied by the server-side writer validator
/// and frame codec.
TEST(CodecTests, EncodeTimestampSeriesForInt64Channel) {
    const std::vector data_types = {x::telem::INT64_T};
    const std::vector<channel::Key> channels = {65537};
    Codec codec(channels, data_types);

    auto frame = x::telem::Frame(1);
    auto series = x::telem::Series(x::telem::Timestamp(x::telem::SECOND));
    series.time_range = {x::telem::Timestamp(1000), x::telem::Timestamp(2000)};
    series.alignment = x::telem::Alignment(10);
    frame.emplace(65537, std::move(series));

    std::vector<uint8_t> encoded;
    ASSERT_NIL(codec.encode(frame, encoded));
    ASSERT_FALSE(encoded.empty());
}

/// @brief it should return a validation error when the frame has a key that was not
/// provided to the codec.
TEST(CodecTests, EncodeFrameUnknownKey) {
    const std::vector data_types = {x::telem::FLOAT32_T, x::telem::FLOAT64_T};
    const std::vector<channel::Key> channels = {65537, 65538};
    Codec codec(channels, data_types);

    auto frame = x::telem::Frame(1);
    auto series = x::telem::Series(std::vector{7, 8, 9});
    series.time_range = {x::telem::Timestamp(1500), x::telem::Timestamp(2500)};
    series.alignment = x::telem::Alignment(30);
    // Using key 65539 which wasn't provided to the codec
    frame.emplace(65539, std::move(series));

    std::vector<uint8_t> encoded;
    auto err = codec.encode(frame, encoded);

    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    ASSERT_TRUE(err.message().contains("extra key"));
}

namespace {
std::vector<uint8_t> from_hex(std::string h) {
    std::erase(h, ' ');
    std::vector<uint8_t> out;
    for (size_t i = 0; i + 1 < h.size(); i += 2)
        out.push_back(static_cast<uint8_t>(std::stoul(h.substr(i, 2), nullptr, 16)));
    return out;
}

std::string to_hex(const uint8_t *data, const size_t size) {
    static constexpr char digits[] = "0123456789abcdef";
    std::string out;
    for (size_t i = 0; i < size; i++) {
        out += digits[data[i] >> 4];
        out += digits[data[i] & 0xF];
    }
    return out;
}

/// @brief returns the time range of a golden series, or a zero range when it has none.
x::telem::TimeRange time_range_of(const nlohmann::json &s) {
    const auto tr = s.value("time_range", std::vector<int64_t>{0, 0});
    return x::telem::TimeRange(x::telem::Timestamp(tr[0]), x::telem::Timestamp(tr[1]));
}

/// @brief returns a series of the golden series' data, which holds each variable sample
/// after its 4-byte little-endian length.
x::telem::Series
data_of(const x::telem::DataType &dt, const std::vector<uint8_t> &data) {
    if (!dt.is_variable()) {
        const size_t count = data.size() / dt.density();
        auto ser = x::telem::Series(dt, count);
        ser.write(data.data(), count);
        return ser;
    }
    std::vector<std::string> samples;
    for (size_t at = 0; at + 4 <= data.size();) {
        const size_t n = data[at] | data[at + 1] << 8 | data[at + 2] << 16 |
                         data[at + 3] << 24;
        samples.emplace_back(reinterpret_cast<const char *>(data.data() + at + 4), n);
        at += 4 + n;
    }
    return x::telem::Series(samples, dt);
}

x::telem::Series series_of(const nlohmann::json &s) {
    const x::telem::DataType dt(s["data_type"].get<std::string>());
    auto ser = data_of(dt, from_hex(s["data"].get<std::string>()));
    ser.clock = s.value("clock", 0U);
    ser.time_range = time_range_of(s);
    ser.alignment = x::telem::Alignment(s.value("alignment", std::uint64_t{0}));
    return ser;
}

/// @brief the first frame of a float32 key 1 whose one sample, 1.0, has clock 5. Byte
/// 5 is the extension flags, byte 6 the type code, byte 15 the override kinds, and
/// bytes 20 to 23 the next override ordinal.
const std::string
    CLOCK_FRAME = "BF 01000000 03 09 01000000 00000000 02 05000000 FFFFFFFF 0000803F";

const std::string
    WORKED_EXAMPLE = "BF 01000000 0B 0901 01000000 05000000 02000000 01000000"
                     " E803000000000000 D007000000000000"
                     " 03 0A 05000000 FFFFFFFF 000000000000F03F 0000000000000040 0100";

void put_u32(std::vector<uint8_t> &b, const size_t at, const uint32_t v) {
    for (int i = 0; i < 4; i++)
        b[at + i] = static_cast<uint8_t>(v >> (8 * i));
}
}

/// @brief it should encode and decode each golden frame byte for byte. The frames are
/// shared with the Go, TypeScript, and Python codecs.
TEST(CodecTests, GoldenFrames) {
    std::ifstream file("core/testdata/framecodec/vectors.json");
    ASSERT_TRUE(file.good());
    const auto vectors = nlohmann::json::parse(file);
    ASSERT_FALSE(vectors["cases"].empty());
    for (const auto &c: vectors["cases"]) {
        const auto keys = c["keys"].get<std::vector<channel::Key>>();
        std::vector<x::telem::DataType> data_types;
        for (const auto &dt: c["data_types"])
            data_types.emplace_back(dt.get<std::string>());
        Codec enc(keys, data_types);
        Codec dec(keys, data_types);
        for (const auto &f: c["frames"]) {
            const auto name = c["name"].get<std::string>() + ": " +
                              f["name"].get<std::string>();
            x::telem::Frame fr(f["series"].size());
            for (const auto &s: f["series"])
                fr.emplace(s["key"].get<channel::Key>(), series_of(s));
            std::vector<uint8_t> encoded;
            ASSERT_NIL(enc.encode(fr, encoded));
            ASSERT_EQ(
                to_hex(encoded.data(), encoded.size()),
                f["encoded"].get<std::string>()
            ) << name;
            const auto decoded = ASSERT_NIL_P(
                dec.decode(from_hex(f["encoded"].get<std::string>()))
            );
            // A clock that the read does not name decodes as a time, not a channel.
            const auto requested = [&keys](const channel::Key k) {
                return std::ranges::contains(keys, k);
            };
            std::vector<const x::telem::Series *> declared;
            if (decoded.times != nullptr)
                for (const auto &t: *decoded.times)
                    if (!requested(t.series.clock)) declared.push_back(&t.series);
            ASSERT_EQ(decoded.size() + declared.size(), f["series"].size()) << name;
            size_t channel = 0;
            size_t time = 0;
            for (const auto &want: f["series"]) {
                const auto key = want["key"].get<channel::Key>();
                const x::telem::Series *ser = nullptr;
                if (requested(key)) {
                    ASSERT_EQ(decoded.channels->at(channel), key) << name;
                    ser = &decoded.series->at(channel++);
                } else {
                    ser = declared.at(time++);
                    ASSERT_EQ(ser->clock, key) << name;
                }
                const auto &got = *ser;
                ASSERT_EQ(
                    got.data_type().name(),
                    want.value(
                        "decoded_data_type",
                        want["data_type"].get<std::string>()
                    )
                ) << name;
                ASSERT_EQ(got.clock, want.value("clock", 0U)) << name;
                ASSERT_EQ(got.time_range, time_range_of(want)) << name;
                ASSERT_EQ(
                    got.alignment.uint64(),
                    want.value("alignment", std::uint64_t{0})
                ) << name;
                ASSERT_EQ(
                    to_hex(
                        reinterpret_cast<const uint8_t *>(got.data()),
                        got.byte_size()
                    ),
                    want["data"].get<std::string>()
                ) << name;
            }
        }
    }
}

/// @brief it should count a key named twice once.
TEST(CodecTests, KeyNamedTwiceCountsOnce) {
    Codec enc({1, 1}, {x::telem::FLOAT32_T, x::telem::FLOAT32_T});
    std::vector<uint8_t> encoded;
    ASSERT_NIL(enc.encode(x::telem::Frame(1, x::telem::Series(1.0f)), encoded));
    ASSERT_EQ(encoded, from_hex("BF 01000000 01 09 01000000 0000803F"));
}

/// @brief it should label an int64 series on a timestamp key with no override.
TEST(CodecTests, Int64OnTimestampKeyNeedsNoOverride) {
    Codec enc({1}, {x::telem::TIMESTAMP_T});
    std::vector<uint8_t> encoded;
    ASSERT_NIL(enc.encode(
        x::telem::Frame(1, x::telem::Series(std::vector<int64_t>{7})),
        encoded
    ));
    ASSERT_EQ(encoded, from_hex("BF 01000000 01 0B 01000000 0700000000000000"));
    Codec dec({1}, {x::telem::TIMESTAMP_T});
    const auto decoded = ASSERT_NIL_P(dec.decode(encoded));
    ASSERT_EQ(decoded.series->at(0).data_type(), x::telem::TIMESTAMP_T);
}

/// @brief it should commit nothing when a frame fails to encode.
TEST(CodecTests, EncodeErrorCommitsNothing) {
    Codec c({1}, {x::telem::FLOAT32_T});
    auto bad = x::telem::Series(x::telem::DataType("int128"), 0);
    bad.clock = 5;
    std::vector<uint8_t> encoded;
    const auto err = c.encode(x::telem::Frame(1, std::move(bad)), encoded);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    ASSERT_EQ(err.data(), "data type \"int128\" of channel 1 has no type code");
    auto good = x::telem::Series(std::vector<float>{1});
    good.clock = 5;
    ASSERT_NIL(c.encode(x::telem::Frame(1, std::move(good)), encoded));
    ASSERT_EQ(encoded, from_hex(CLOCK_FRAME));
}

/// @brief it should refuse a series whose sample count a frame length field cannot
/// hold.
TEST(CodecTests, EncodeRejectsSeriesPastLengthField) {
    // A resize allocates the samples without writing them, so they take no memory
    // until a page is read.
    auto huge = x::telem::Series(x::telem::UINT8_T, 0);
    huge.resize(std::size_t{1} << 32);
    Codec c({6}, {x::telem::UINT8_T});
    std::vector<uint8_t> encoded;
    const auto err = c.encode(x::telem::Frame(6, std::move(huge)), encoded);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "series of channel 6 holds 4294967296 samples, more than a frame length "
        "field holds"
    );
}

/// @brief it should reject a malformed frame with a pinned message, and drop its
/// state.
TEST(CodecTests, Rejects) {
    using Corrupt = std::function<void(std::vector<uint8_t> &)>;
    const std::vector<std::pair<Corrupt, std::string>> cases = {
        {[](auto &b) { b[5] |= 0b100; },
         "remote sent extension flags 00000111, which hold a reserved bit"},
        {[](auto &b) { b[5] |= 0b1000'0000; },
         "remote sent extension flags 10000011, which hold a reserved bit"},
        {[](auto &b) { b[5] = 0; }, "remote sent extension flags of 0"},
        {[](auto &b) { b[6] = 0; },
         "remote sent data type code 0, which this codec does not know"},
        {[](auto &b) { b[6] = 17; },
         "remote sent data type code 17, which this codec does not know"},
        {[](auto &b) { b[6] = 13; },
         "remote sent variable data type string under a shared length"},
        {[](auto &b) { b[15] = 0; }, "remote sent override kinds of 0 for series 0"},
        {[](auto &b) { b[15] |= 0b100; },
         "remote sent override kinds 00000110 for series 0, which hold a reserved bit"},
        {[](auto &b) { put_u32(b, 20, 0); },
         "remote sent next override 0, which is not after series 0"},
        {[](auto &b) { put_u32(b, 20, 1); },
         "remote ended the frame with the override for series 1 pending"},
        {[](auto &b) { b.push_back(0); }, "remote sent bytes after the last series"},
    };
    for (const auto &[corrupt, msg]: cases) {
        Codec dec({1}, {x::telem::FLOAT32_T});
        auto b = from_hex(CLOCK_FRAME);
        corrupt(b);
        const auto [_, err] = dec.decode(b);
        ASSERT_OCCURRED_AS(err, x::errors::DECODE);
        ASSERT_EQ(err.data(), msg);
        const auto [next, dropped] = dec.decode(from_hex(CLOCK_FRAME));
        ASSERT_EQ(
            dropped.data(),
            "remote sent a frame for state 1 after a frame of it failed to decode"
        );
    }
}

/// @brief it should reject a second type declaration, and name the older codec of a
/// remote that declares none.
TEST(CodecTests, RejectsDeclarationErrors) {
    Codec dec({1}, {x::telem::FLOAT32_T});
    ASSERT_NIL_P(dec.decode(from_hex(CLOCK_FRAME)));
    ASSERT_EQ(
        dec.decode(from_hex(CLOCK_FRAME)).second.data(),
        "remote declared the types of state 1 twice"
    );
    Codec fresh({1}, {x::telem::FLOAT32_T});
    ASSERT_EQ(
        fresh.decode(from_hex("3F 01000000 01000000 0000803F")).second.data(),
        "remote sent no type declaration for state 1, so it runs an older codec, "
        "which this codec does not support"
    );
}

/// @brief it should reject a malformed list of declared clocks.
TEST(CodecTests, RejectsDeclaredClockErrors) {
    const auto worked = [] {
        return Codec({6, 8}, {x::telem::FLOAT32_T, x::telem::UINT8_T});
    };
    auto requested = from_hex(WORKED_EXAMPLE);
    put_u32(requested, 12, 6);
    ASSERT_EQ(
        worked().decode(requested).second.data(),
        "remote declared clock 6, which the request names"
    );
    auto overridden = from_hex(WORKED_EXAMPLE);
    put_u32(overridden, 20, 0);
    overridden.insert(overridden.begin() + 24, 0b10);
    ASSERT_EQ(
        worked().decode(overridden).second.data(),
        "remote sent an override for declared clock 5"
    );
    auto huge = from_hex(WORKED_EXAMPLE);
    put_u32(huge, 8, 0xFFFFFFFF);
    ASSERT_EQ(
        worked().decode(huge).second.data(),
        "remote sent a frame that ends early"
    );
    Codec c({6}, {x::telem::FLOAT32_T});
    auto t5 = x::telem::Series(std::vector<int64_t>{1});
    t5.clock = 5;
    auto t7 = x::telem::Series(std::vector<int64_t>{1});
    t7.clock = 7;
    x::telem::Frame fr(3);
    fr.emplace(5, std::move(t5));
    fr.emplace(6, x::telem::Series(std::vector<float>{1}));
    fr.emplace(7, std::move(t7));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(c.encode(fr, encoded));
    put_u32(encoded, 11, 7);
    put_u32(encoded, 15, 5);
    ASSERT_EQ(
        c.decode(encoded).second.data(),
        "remote declared clock 5 after clock 7, so the list is not ascending"
    );
}

/// @brief it should reject a frame shorter than the length it declares for a series.
TEST(CodecTests, RejectsSeriesPastFrameEnd) {
    auto short_frame = from_hex("BF 01000000 01 09 01000000 0000803F");
    put_u32(short_frame, 7, 0xFFFFFFFF);
    Codec dec({1}, {x::telem::FLOAT32_T});
    const auto err = dec.decode(short_frame).second;
    ASSERT_OCCURRED_AS(err, x::errors::DECODE);
    ASSERT_EQ(err.data(), "remote sent a frame that ends early");
}

/// @brief it should declare an unrequested time series that no requested series names
/// as its clock.
TEST(CodecTests, DeclaresAnUnnamedClock) {
    Codec c({6}, {x::telem::FLOAT32_T});
    auto stamps = x::telem::Series(std::vector<int64_t>{1});
    stamps.clock = 9;
    x::telem::Frame fr(2);
    fr.emplace(6, x::telem::Series(std::vector<float>{1}));
    fr.emplace(9, std::move(stamps));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(c.encode(fr, encoded));
    ASSERT_EQ(
        std::vector<uint8_t>(encoded.begin() + 7, encoded.begin() + 15),
        from_hex("01000000 09000000")
    );
}

/// @brief it should keep a declared clock list unchanged when a frame carries one of
/// its clocks and the agreed clocks still name the others. The Go encoder sends this
/// frame with no extension.
TEST(CodecTests, KeepsDeclaredClocksWhenOneIsInTheFrame) {
    const std::vector<channel::Key> keys = {10, 11, 12};
    const std::vector data_types = {
        x::telem::FLOAT32_T,
        x::telem::FLOAT32_T,
        x::telem::FLOAT32_T
    };
    Codec enc(keys, data_types);
    Codec dec(keys, data_types);
    const auto clocked = [](auto s, const std::uint32_t clock) {
        s.clock = clock;
        return s;
    };
    const auto ts = [&](const std::uint32_t clock, const int64_t v) {
        return clocked(x::telem::Series(std::vector<int64_t>{v}), clock);
    };
    const auto f32 = [&](const std::uint32_t clock, const float v) {
        return clocked(x::telem::Series(std::vector<float>{v}), clock);
    };
    x::telem::Frame first(6);
    first.emplace(2, ts(2, 1));
    first.emplace(3, ts(3, 1));
    first.emplace(9, ts(9, 1));
    first.emplace(10, f32(2, 1));
    first.emplace(11, f32(3, 1));
    first.emplace(12, f32(9, 1));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(enc.encode(first, encoded));
    ASSERT_NIL_P(dec.decode(encoded));
    x::telem::Frame second(4);
    second.emplace(9, ts(9, 2));
    second.emplace(10, f32(2, 2));
    second.emplace(11, f32(3, 2));
    second.emplace(12, f32(9, 2));
    ASSERT_NIL(enc.encode(second, encoded));
    EXPECT_EQ(
        to_hex(encoded.data(), encoded.size()),
        "3e01000000010000000900000002000000000000000a000000000000400b0000000000"
        "00400c00000000000040"
    );
    ASSERT_NIL_P(dec.decode(encoded));
}

/// @brief returns a timestamp series of the given stamps.
x::telem::Series stamps(const std::vector<int64_t> &v) {
    return x::telem::Series(v, x::telem::TIMESTAMP_T);
}

/// @brief returns a float32 series of v timed by clock.
x::telem::Series timed(const float v, const std::uint32_t clock) {
    auto s = x::telem::Series(std::vector<float>{v});
    s.clock = clock;
    return s;
}

/// @brief encodes frame with a new codec of one float32 channel, 10, and returns the
/// bytes.
std::vector<uint8_t> encode_one(
    const x::telem::Frame &frame,
    const std::vector<std::uint32_t> &clocks = {},
    const std::vector<channel::Key> &keys = {10}
) {
    std::vector<x::telem::DataType> types(keys.size(), x::telem::FLOAT32_T);
    for (std::size_t i = 0; i < keys.size(); i++)
        if (keys[i] != 10) types[i] = x::telem::TIMESTAMP_T;
    Codec codec(keys, types);
    std::vector<uint8_t> out;
    EXPECT_NIL(codec.encode(frame, out, clocks));
    return out;
}

/// @brief returns the error of encoding frame with a codec of channel 10.
x::errors::Error
encode_err(const x::telem::Frame &frame, const std::vector<std::uint32_t> &clocks) {
    Codec codec({10}, {x::telem::FLOAT32_T});
    std::vector<uint8_t> out;
    return codec.encode(frame, out, clocks);
}

/// @brief it should write a time under the clock of its group as a declared clock,
/// in the same bytes as the time under its clock key.
TEST(CodecTimes, WritesTimeAsDeclaredClock) {
    x::telem::Frame by_group(1);
    by_group.emplace(10, timed(1, 5));
    by_group.emplace_time(0, stamps({7}));
    x::telem::Frame by_key(2);
    by_key.emplace(10, timed(1, 5));
    auto clock = stamps({7});
    clock.clock = 5;
    by_key.emplace(5, std::move(clock));
    EXPECT_EQ(encode_one(by_group, {5}), encode_one(by_key));
}

/// @brief it should write a time whose clock is an index channel of the open as that
/// channel's series.
TEST(CodecTimes, WritesTimeUnderIndexOfOpen) {
    x::telem::Frame by_group(1);
    by_group.emplace(10, timed(1, 0));
    by_group.emplace_time(0, stamps({7, 8}));
    x::telem::Frame by_key(2);
    by_key.emplace(10, timed(1, 0));
    by_key.emplace(4, stamps({7, 8}));
    EXPECT_EQ(encode_one(by_group, {4}, {4, 10}), encode_one(by_key, {}, {4, 10}));
}

/// @returns the time of clock in fr, or null when fr holds none.
const x::telem::Series *time_of(const x::telem::Frame &fr, const std::uint32_t clock) {
    if (fr.times == nullptr) return nullptr;
    for (const auto &t: *fr.times)
        if (t.series.clock == clock) return &t.series;
    return nullptr;
}

/// @brief it should decode a time sent by group as the time of its clock, and not as a
/// channel the read did not name.
TEST(CodecTimes, RoundTrip) {
    Codec enc({10}, {x::telem::FLOAT32_T});
    Codec dec({10}, {x::telem::FLOAT32_T});
    x::telem::Frame fr(1);
    fr.emplace(10, timed(1, 5));
    fr.emplace_time(0, stamps({7}));
    std::vector<uint8_t> out;
    ASSERT_NIL(enc.encode(fr, out, {5}));
    const auto got = ASSERT_NIL_P(dec.decode(out));
    ASSERT_FALSE(got.contains(5));
    ASSERT_EQ(got.size(), 1);
    const auto *time = time_of(got, 5);
    ASSERT_NE(time, nullptr);
    EXPECT_EQ(time->at<int64_t>(0), 7);
    EXPECT_EQ(got.times->at(0).group, x::telem::NO_GROUP);
    EXPECT_EQ(got.at<float>(10, 0), 1);
}

/// @brief returns what a decoder of a read of requested gets for frame, sent by a
/// codec that opens on the keys of frame.
x::telem::Frame read_back(
    const std::vector<channel::Key> &requested,
    const std::vector<x::telem::DataType> &types,
    const x::telem::Frame &frame
) {
    Codec enc(requested, types);
    Codec dec(requested, types);
    std::vector<uint8_t> out;
    EXPECT_NIL(enc.encode(frame, out));
    auto [got, err] = dec.decode(out);
    EXPECT_NIL(err);
    return std::move(got);
}

/// @brief it should show a requested index as its channel and as the time of the data
/// on its clock.
TEST(CodecTimes, RequestedIndexIsChannelAndTime) {
    x::telem::Frame fr(2);
    auto index = stamps({7});
    index.clock = 5;
    fr.emplace(5, std::move(index));
    fr.emplace(10, timed(1, 5));
    const auto got = read_back(
        {5, 10},
        {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
        fr
    );
    ASSERT_TRUE(got.contains(5));
    EXPECT_EQ(got.at<int64_t>(5, 0), 7);
    const auto *time = time_of(got, 5);
    ASSERT_NE(time, nullptr);
    EXPECT_EQ(time->at<int64_t>(0), 7);
}

/// @brief it should give the index alone its samples and no time.
TEST(CodecTimes, IndexAloneHasNoTime) {
    x::telem::Frame fr(1);
    auto index = stamps({7});
    index.clock = 5;
    fr.emplace(5, std::move(index));
    const auto got = read_back({5}, {x::telem::TIMESTAMP_T}, fr);
    EXPECT_EQ(got.at<int64_t>(5, 0), 7);
    EXPECT_EQ(got.times, nullptr);
}

/// @brief it should add no index entry to a calculation's streamed frame, which holds
/// the calculation on a clock that the stream did not name.
TEST(CodecTimes, CalculationStreamAddsNoIndexEntry) {
    x::telem::Frame fr(1);
    fr.emplace(20, timed(3, 5));
    fr.emplace_time(0, stamps({7}));
    Codec enc({20}, {x::telem::FLOAT32_T});
    Codec dec;
    dec.update_decode_only({20});
    std::vector<uint8_t> out;
    ASSERT_NIL(enc.encode(fr, out, {5}));
    const auto got = ASSERT_NIL_P(dec.decode(out));
    ASSERT_EQ(*got.channels, std::vector<channel::Key>{20});
    const auto *time = time_of(got, 5);
    ASSERT_NE(time, nullptr);
    EXPECT_EQ(time->at<int64_t>(0), 7);
}

/// @brief it should show a history read of an index and a calculation on its clock as
/// the index's channel and the calculation's time.
TEST(CodecTimes, HistoryReadOfIndexAndCalculation) {
    x::telem::Frame fr(2);
    auto index = stamps({7, 8});
    index.clock = 5;
    fr.emplace(5, std::move(index));
    auto calc = x::telem::Series(std::vector<float>{1, 2});
    calc.clock = 5;
    fr.emplace(20, std::move(calc));
    const auto got = read_back(
        {5, 20},
        {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
        fr
    );
    ASSERT_EQ(got.size(), 2);
    EXPECT_EQ(got.at<int64_t>(5, 1), 8);
    const auto *time = time_of(got, 5);
    ASSERT_NE(time, nullptr);
    EXPECT_EQ(time->at<int64_t>(1), 8);
}

/// @brief it should write each time under the clock at the position of its group,
/// whatever the order of the clock keys.
TEST(CodecTimes, MapsGroupsByPositionNotKeyOrder) {
    Codec enc({10}, {x::telem::FLOAT32_T});
    Codec dec({10}, {x::telem::FLOAT32_T});
    x::telem::Frame fr(1);
    fr.emplace(10, timed(1, 5));
    fr.emplace_time(0, stamps({7}));
    fr.emplace_time(1, stamps({8}));
    std::vector<uint8_t> out;
    ASSERT_NIL(enc.encode(fr, out, {9, 5}));
    const auto got = ASSERT_NIL_P(dec.decode(out));
    ASSERT_NE(time_of(got, 9), nullptr);
    ASSERT_NE(time_of(got, 5), nullptr);
    EXPECT_EQ(time_of(got, 9)->at<int64_t>(0), 7);
    EXPECT_EQ(time_of(got, 5)->at<int64_t>(0), 8);
}

/// @brief it should encode one frame through two writers, each under its own clocks,
/// and leave the frame as it was.
TEST(CodecTimes, OneFrameThroughTwoWriters) {
    x::telem::Frame fr(1);
    fr.emplace(10, timed(1, 0));
    fr.emplace_time(0, stamps({7}));
    const auto decode_with = [&fr](const std::uint32_t clock) {
        Codec enc({10}, {x::telem::FLOAT32_T});
        Codec dec({10}, {x::telem::FLOAT32_T});
        std::vector<uint8_t> out;
        EXPECT_NIL(enc.encode(fr, out, {clock}));
        return dec.decode(out);
    };
    const auto first = ASSERT_NIL_P(decode_with(5));
    const auto second = ASSERT_NIL_P(decode_with(6));
    ASSERT_NE(time_of(first, 5), nullptr);
    EXPECT_EQ(time_of(first, 5)->at<int64_t>(0), 7);
    EXPECT_EQ(time_of(first, 6), nullptr);
    ASSERT_NE(time_of(second, 6), nullptr);
    EXPECT_EQ(time_of(second, 6)->at<int64_t>(0), 7);
    EXPECT_EQ(time_of(second, 5), nullptr);
    ASSERT_EQ(fr.times->size(), 1);
    EXPECT_EQ(fr.times->at(0).group, 0);
}

/// @brief it should send equal times of groups that share a clock once, in the same
/// bytes as one time.
TEST(CodecTimes, SendsEqualTimesOfSharedClockOnce) {
    x::telem::Frame both(1);
    both.emplace(10, timed(1, 5));
    both.emplace_time(0, stamps({7}));
    both.emplace_time(1, stamps({7}));
    x::telem::Frame one(1);
    one.emplace(10, timed(1, 5));
    one.emplace_time(0, stamps({7}));
    EXPECT_EQ(encode_one(both, {5, 5}), encode_one(one, {5, 5}));
}

/// @brief it should send a time once when it equals the series under its clock key.
TEST(CodecTimes, SendsTimeBesideEqualSeriesOnce) {
    x::telem::Frame both(2);
    both.emplace(10, timed(1, 0));
    both.emplace(4, stamps({7}));
    both.emplace_time(0, stamps({7}));
    x::telem::Frame one(2);
    one.emplace(10, timed(1, 0));
    one.emplace(4, stamps({7}));
    EXPECT_EQ(encode_one(both, {4}, {4, 10}), encode_one(one, {4}, {4, 10}));
}

/// @brief it should refuse times of groups that share a clock when they differ.
TEST(CodecTimes, RefusesDifferentTimesOfSharedClock) {
    x::telem::Frame fr(1);
    fr.emplace(10, timed(1, 5));
    fr.emplace_time(0, stamps({7}));
    fr.emplace_time(1, stamps({8}));
    const auto err = encode_err(fr, {5, 5});
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "time group 0 and time group 1 share a clock, so their times must be equal"
    );
}

/// @brief it should refuse a time that differs from the series under its clock key.
TEST(CodecTimes, RefusesTimeBesideDifferentSeries) {
    Codec codec({4, 10}, {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T});
    x::telem::Frame fr(2);
    fr.emplace(10, timed(1, 0));
    fr.emplace(4, stamps({7}));
    fr.emplace_time(0, stamps({8}));
    std::vector<uint8_t> out;
    const auto err = codec.encode(fr, out, {4});
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "the series of channel 4 and time group 0 share a clock, so their times "
        "must be equal"
    );
}

/// @brief it should refuse each time it cannot place, before it sends anything.
TEST(CodecTimes, RefusesTimesItCannotPlace) {
    const auto refused = [](const std::uint32_t group,
                            x::telem::Series &&time,
                            const std::vector<std::uint32_t> &clocks,
                            const std::string &message) {
        x::telem::Frame fr(1);
        fr.emplace(10, timed(1, 0));
        fr.emplace_time(group, std::move(time));
        const auto err = encode_err(fr, clocks);
        ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
        EXPECT_EQ(err.data(), message);
    };
    refused(
        0,
        stamps({1}),
        {},
        "the writer declares no time_groups, so a frame cannot hold time by group"
    );
    refused(
        2,
        stamps({1}),
        {5},
        "the frame holds time for time group 2, but the writer has 1 time group"
    );
    refused(
        3,
        stamps({1}),
        {5, 6},
        "the frame holds time for time group 3, but the writer has 2 time groups"
    );
    refused(
        x::telem::NO_GROUP,
        stamps({1}),
        {5},
        "the frame holds a time with no time group"
    );
    refused(
        0,
        x::telem::Series(std::vector<float>{1}),
        {5},
        "the time of time group 0 is float32, but a time must be timestamp or int64"
    );
}

/// @brief it should refuse a frame that holds the time of one group twice.
TEST(CodecTimes, RefusesGroupTwice) {
    x::telem::Frame fr(1);
    fr.emplace(10, timed(1, 5));
    fr.emplace_time(0, stamps({7}));
    fr.emplace_time(0, stamps({7}));
    const auto err = encode_err(fr, {5});
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "the frame holds time for time group 0 twice");
}

/// @brief it should accept an int64 time, and the clocks of a writer with no time in
/// the frame.
TEST(CodecTimes, AcceptsInt64TimeAndFrameWithoutTime) {
    x::telem::Frame fr(1);
    fr.emplace(10, timed(1, 5));
    fr.emplace_time(0, x::telem::Series(std::vector<int64_t>{7}));
    EXPECT_FALSE(encode_one(fr, {5}).empty());
    x::telem::Frame plain(1);
    plain.emplace(10, timed(1, 0));
    EXPECT_EQ(encode_one(plain, {5}), encode_one(plain));
}
}
