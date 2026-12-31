// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <cstdint>
#include <fstream>
#include <functional>
#include <sstream>
#include <stdexcept>
#include <string>
#include <thread>
#include <tuple>
#include <utility>
#include <vector>

#include "gmock/gmock.h"
#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/framer/framer.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/channel/channel.pb.h"

namespace synnax::framer {
namespace {
/// @returns a series of samples with the given alignment and time range.
template<typename T>
x::telem::Series series(
    const std::vector<T> &samples,
    const std::uint64_t alignment = 0,
    const x::telem::TimeRange &tr = {x::telem::Timestamp(0), x::telem::Timestamp(0)}
) {
    x::telem::Series s(samples);
    s.alignment = x::telem::Alignment(alignment);
    s.time_range = tr;
    return s;
}

/// @returns a boolean series of samples, each 0 or 1.
x::telem::Series booleans(const std::vector<std::uint8_t> &samples) {
    return {samples.data(), samples.size(), x::telem::BOOLEAN_T};
}

/// @returns a frame that holds each series under the key at its position in keys.
template<typename... S>
x::telem::Frame frame_of(const std::vector<channel::Key> &keys, S &&...series) {
    x::telem::Frame fr(keys.size());
    std::size_t i = 0;
    (fr.emplace(keys[i++], std::forward<S>(series)), ...);
    return fr;
}

/// @brief encodes frame with a codec of keys and data_types, and expects the decode to
/// equal frame.
void assert_round_trip(
    const std::string &name,
    const std::vector<channel::Key> &keys,
    const std::vector<x::telem::DataType> &data_types,
    const x::telem::Frame &frame
) {
    SCOPED_TRACE(name);
    Codec codec(keys, data_types);
    std::vector<uint8_t> encoded;
    ASSERT_NIL(codec.encode(frame, encoded));
    const auto decoded = ASSERT_NIL_P(codec.decode(encoded));
    assert_frames_equal(frame, decoded);
}
}

/// @brief it should decode each frame that it encodes to the same frame.
TEST(CodecTests, RoundTrips) {
    using x::telem::BOOLEAN_T;
    using x::telem::FLOAT32_T;
    using x::telem::FLOAT64_T;
    using x::telem::INT32_T;
    using x::telem::UINT8_T;
    const x::telem::TimeRange tr{x::telem::Timestamp(1000), x::telem::Timestamp(2000)};
    const std::vector<channel::Key> keys{65537, 65538, 65539};
    const std::vector floats(3, FLOAT32_T);
    const auto varied = frame_of(
        keys,
        series<float>({1, 2, 3}, 10, tr),
        series<double>({4, 5, 6}, 20, tr),
        series<std::int32_t>(
            {7, 8, 9},
            30,
            {x::telem::Timestamp(1500), x::telem::Timestamp(2500)}
        )
    );
    assert_round_trip(
        "types, alignments, and time ranges that differ",
        keys,
        {FLOAT32_T, FLOAT64_T, INT32_T},
        varied
    );
    assert_round_trip(
        "a key that the frame lacks",
        {65537, 65538, 65539, 65540},
        {FLOAT32_T, FLOAT64_T, INT32_T, FLOAT32_T},
        varied
    );
    assert_round_trip(
        "one key of five",
        {1, 2, 3, 4, 5},
        std::vector(5, UINT8_T),
        frame_of({3}, series<std::uint8_t>({1, 2, 3, 4, 5}))
    );
    assert_round_trip(
        "one alignment and one time range",
        keys,
        floats,
        frame_of(
            keys,
            series<float>({1, 2, 3}, 10, tr),
            series<float>({4, 5, 6}, 10, tr),
            series<float>({7, 8, 9}, 10, tr)
        )
    );
    assert_round_trip(
        "no alignment and no time range",
        keys,
        floats,
        frame_of(
            keys,
            series<float>({1, 2, 3}),
            series<float>({4, 5, 6}),
            series<float>({7, 8, 9})
        )
    );
    assert_round_trip(
        "lengths that differ",
        keys,
        floats,
        frame_of(
            keys,
            series<float>({1, 2, 3}, 10, tr),
            series<float>({4, 5, 6, 7}, 10, tr),
            series<float>({7, 8}, 10, tr)
        )
    );
    assert_round_trip(
        "100,000 samples",
        {65537},
        {FLOAT32_T},
        frame_of({65537}, series(std::vector(100000, 3.14159f), 42, tr))
    );
    assert_round_trip(
        "a type that is not the type of the key",
        {65537},
        {FLOAT32_T},
        frame_of({65537}, series<std::int32_t>({1, 2, 3}))
    );
    assert_round_trip("one boolean", {1}, {BOOLEAN_T}, frame_of({1}, booleans({1})));
    assert_round_trip(
        "a full byte of booleans",
        {1},
        {BOOLEAN_T},
        frame_of({1}, booleans({1, 0, 1, 0, 1, 0, 1, 0}))
    );
    assert_round_trip(
        "one boolean past a byte",
        {1},
        {BOOLEAN_T},
        frame_of({1}, booleans({1, 0, 1, 0, 1, 0, 1, 0, 1}))
    );
    assert_round_trip(
        "booleans beside other types",
        {1, 2, 3},
        {BOOLEAN_T, FLOAT32_T, UINT8_T},
        frame_of(
            {1, 2, 3},
            booleans({1, 0, 1}),
            series<float>({1.5, 2.5, 3.5}),
            series<std::uint8_t>({7, 8, 9})
        )
    );
}

/// @brief it should decode the frames of channels that it never retrieved after
/// update_decode_only, whatever the order and repeats of its keys, and throw on an
/// encode while that state is the newest.
TEST(CodecTests, UpdateDecodeOnly) {
    const x::telem::TimeRange tr{x::telem::Timestamp(1000), x::telem::Timestamp(2000)};
    const auto frame = frame_of(
        {65537, 65538},
        series<double>({1.5, 2.5}, 10, tr),
        series<std::int32_t>({7, 8}, 10, tr)
    );
    Codec encoder({65537, 65538}, {x::telem::FLOAT64_T, x::telem::INT32_T});
    Codec decoder;
    // The Core numbers no state for an update with no keys.
    decoder.update_decode_only({});
    decoder.update_decode_only({65538, 65537, 65538});
    std::vector<uint8_t> encoded;
    for (int i = 0; i < 2; i++) {
        ASSERT_NIL(encoder.encode(frame, encoded));
        const auto decoded = ASSERT_NIL_P(decoder.decode(encoded));
        assert_frames_equal(frame, decoded);
    }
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

/// @brief it should return a validation error when the frame has a key that was not
/// provided to the codec.
TEST(CodecTests, EncodeFrameUnknownKey) {
    Codec codec({65537, 65538}, {x::telem::FLOAT32_T, x::telem::FLOAT64_T});
    std::vector<uint8_t> encoded;
    const auto err = codec.encode(
        frame_of({65539}, series<std::int32_t>({7, 8, 9})),
        encoded
    );
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "frame contains extra key 65539 not provided when opening the writer"
    );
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
    ser.unit_key = s.value("unit_key", std::uint16_t{0});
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

/// @brief a frame to encode, and the clock of each of its time groups.
struct TimedFrame {
    x::telem::Frame frame;
    std::vector<std::uint32_t> clocks;

    /// @brief adds series as the time of a new group on its clock.
    void add_time(x::telem::Series &&series) {
        const auto group = static_cast<std::uint32_t>(this->clocks.size());
        this->clocks.push_back(series.clock);
        this->frame.emplace_time(group, std::move(series));
    }
};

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
            // A clock that the codec does not name goes as the time of a group.
            const auto requested = [&keys](const channel::Key k) {
                return std::ranges::contains(keys, k);
            };
            TimedFrame fr{.frame = x::telem::Frame(f["series"].size())};
            for (const auto &s: f["series"]) {
                const auto key = s["key"].get<channel::Key>();
                if (requested(key))
                    fr.frame.emplace(key, series_of(s));
                else
                    fr.add_time(series_of(s));
            }
            std::vector<uint8_t> encoded;
            ASSERT_NIL(enc.encode(fr.frame, encoded, fr.clocks));
            ASSERT_EQ(
                to_hex(encoded.data(), encoded.size()),
                f["encoded"].get<std::string>()
            ) << name;
            const auto decoded = ASSERT_NIL_P(
                dec.decode(from_hex(f["encoded"].get<std::string>()))
            );
            // It decodes as a time too, not as a channel.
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
                ASSERT_EQ(got.unit_key, want.value("unit_key", std::uint16_t{0}))
                    << name;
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

/// @brief it should give each key its type in any order of the keys.
TEST(CodecTests, KeysInAnyOrder) {
    const auto encode = [](const std::vector<channel::Key> &keys,
                           const std::vector<x::telem::DataType> &types) {
        Codec enc(keys, types);
        std::vector<uint8_t> encoded;
        const auto frame = frame_of({1, 2}, series<float>({1}), series<double>({2}));
        EXPECT_NIL(enc.encode(frame, encoded));
        return encoded;
    };
    ASSERT_EQ(
        encode({2, 1}, {x::telem::FLOAT64_T, x::telem::FLOAT32_T}),
        encode({1, 2}, {x::telem::FLOAT32_T, x::telem::FLOAT64_T})
    );
}

/// @brief it should flag series without alignments whose lengths differ.
TEST(CodecTests, FlagsZeroAlignmentsAndUnequalLengths) {
    Codec enc({1, 2}, {x::telem::FLOAT32_T, x::telem::FLOAT32_T});
    std::vector<uint8_t> encoded;
    const auto frame = frame_of({1, 2}, series<float>({1}), series<float>({1, 2}));
    ASSERT_NIL(enc.encode(frame, encoded));
    ASSERT_EQ(encoded.front(), 0b10110111);
}

/// @brief it should label an int64 series on a timestamp key, and a timestamp series on
/// an int64 key, with the type of the key and no override.
TEST(CodecTests, TimestampAndInt64NeedNoOverride) {
    // A double cannot hold this stamp, and its bytes are 01000000A0CCAC18.
    static constexpr std::int64_t stamp = 1778020940471336961;
    const auto check = [](const x::telem::DataType &type,
                          x::telem::Series &&sent,
                          const std::string &code) {
        SCOPED_TRACE(type.name());
        Codec codec({1}, {type});
        std::vector<uint8_t> encoded;
        ASSERT_NIL(codec.encode(x::telem::Frame(1, std::move(sent)), encoded));
        ASSERT_EQ(
            encoded,
            from_hex("BF 01000000 01 " + code + " 01000000 01000000A0CCAC18")
        );
        const auto decoded = ASSERT_NIL_P(codec.decode(encoded));
        ASSERT_EQ(decoded.series->at(0).data_type(), type);
        ASSERT_EQ(decoded.at<std::int64_t>(1, 0), stamp);
    };
    check(x::telem::TIMESTAMP_T, x::telem::Series(std::vector{stamp}), "0B");
    check(x::telem::INT64_T, x::telem::Series(x::telem::Timestamp(stamp)), "08");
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
        {[](auto &b) { b[6] = 200; },
         "remote sent data type code 200, which this codec does not know"},
        {[](auto &b) { b[6] = 13; },
         "remote sent variable data type string under a shared length"},
        {[](auto &b) { b[15] = 0; }, "remote sent override kinds of 0 for series 0"},
        {[](auto &b) { b[15] |= 0b1000; },
         "remote sent override kinds 00001010 for series 0, which hold a reserved bit"},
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
    TimedFrame fr{.frame = x::telem::Frame(1)};
    fr.add_time(std::move(t5));
    fr.frame.emplace(6, x::telem::Series(std::vector<float>{1}));
    fr.add_time(std::move(t7));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(c.encode(fr.frame, encoded, fr.clocks));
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

/// @brief it should refuse a string series with a sample whose length passes the end of
/// the series.
TEST(CodecTests, RejectsSamplePastSeriesEnd) {
    Codec enc({1}, {x::telem::STRING_T});
    x::telem::Frame fr(1);
    fr.emplace(1, x::telem::Series(std::vector<std::string>{"hi", "xyz"}));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(enc.encode(fr, encoded));
    const std::vector<uint8_t> last = {3, 0, 0, 0, 'x', 'y', 'z'};
    const auto it = std::ranges::search(encoded, last).begin();
    ASSERT_NE(it, encoded.end());
    *it = 4;
    Codec dec({1}, {x::telem::STRING_T});
    const auto err = dec.decode(encoded).second;
    ASSERT_OCCURRED_AS(err, x::errors::DECODE);
    ASSERT_EQ(
        err.data(),
        "remote sent a string series for channel 1 with a sample that passes its end"
    );
}

/// @brief it should declare the clock of a time that no series names as its clock.
TEST(CodecTests, DeclaresAnUnnamedClock) {
    Codec c({6}, {x::telem::FLOAT32_T});
    auto stamps = x::telem::Series(std::vector<int64_t>{1});
    stamps.clock = 9;
    TimedFrame fr{.frame = x::telem::Frame(1)};
    fr.frame.emplace(6, x::telem::Series(std::vector<float>{1}));
    fr.add_time(std::move(stamps));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(c.encode(fr.frame, encoded, fr.clocks));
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
    TimedFrame first{.frame = x::telem::Frame(3)};
    first.add_time(ts(2, 1));
    first.add_time(ts(3, 1));
    first.add_time(ts(9, 1));
    first.frame.emplace(10, f32(2, 1));
    first.frame.emplace(11, f32(3, 1));
    first.frame.emplace(12, f32(9, 1));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(enc.encode(first.frame, encoded, first.clocks));
    ASSERT_NIL_P(dec.decode(encoded));
    TimedFrame second{.frame = x::telem::Frame(3)};
    second.add_time(ts(9, 2));
    second.frame.emplace(10, f32(2, 2));
    second.frame.emplace(11, f32(3, 2));
    second.frame.emplace(12, f32(9, 2));
    ASSERT_NIL(enc.encode(second.frame, encoded, second.clocks));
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
    const std::vector<std::uint32_t> &clocks = {}
) {
    Codec codec({10}, {x::telem::FLOAT32_T});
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

/// @returns the time of clock in fr, or null when fr holds none.
const x::telem::Series *time_of(const x::telem::Frame &fr, const std::uint32_t clock) {
    if (fr.times == nullptr) return nullptr;
    for (const auto &t: *fr.times)
        if (t.series.clock == clock) return &t.series;
    return nullptr;
}

/// @brief it should decode a time sent by group as the time of its clock, and not as a
/// channel the read did not name, in a state of either kind.
TEST(CodecTimes, RoundTrip) {
    for (const bool decode_only: {false, true}) {
        SCOPED_TRACE(decode_only);
        Codec enc({10}, {x::telem::FLOAT32_T});
        Codec dec;
        if (decode_only)
            dec.update_decode_only({10});
        else
            dec = Codec({10}, {x::telem::FLOAT32_T});
        x::telem::Frame fr(1);
        fr.emplace(10, timed(1, 5));
        fr.emplace_time(0, stamps({7}));
        std::vector<uint8_t> out;
        ASSERT_NIL(enc.encode(fr, out, {5}));
        const auto got = ASSERT_NIL_P(dec.decode(out));
        ASSERT_EQ(*got.channels, std::vector<channel::Key>{10});
        const auto *time = time_of(got, 5);
        ASSERT_NE(time, nullptr);
        EXPECT_EQ(time->at<int64_t>(0), 7);
        EXPECT_EQ(got.times->at(0).group, x::telem::NO_GROUP);
        EXPECT_EQ(got.at<float>(10, 0), 1);
    }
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
    return ASSERT_NIL_P(dec.decode(out));
}

/// @brief it should show a requested index as its channel and as the time of the data
/// on its clock.
TEST(CodecTimes, RequestedIndexIsChannelAndTime) {
    x::telem::Frame fr(2);
    auto index = stamps({7, 8});
    index.clock = 5;
    fr.emplace(5, std::move(index));
    auto data = x::telem::Series(std::vector<float>{1, 2});
    data.clock = 5;
    fr.emplace(10, std::move(data));
    const auto got = read_back(
        {5, 10},
        {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
        fr
    );
    ASSERT_EQ(got.size(), 2);
    EXPECT_EQ(got.at<int64_t>(5, 1), 8);
    const auto *time = time_of(got, 5);
    ASSERT_NE(time, nullptr);
    EXPECT_EQ(time->values<int64_t>(), (std::vector<int64_t>{7, 8}));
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

/// @brief it should refuse a series under the key of a clock, beside the time of a
/// group on that clock and alone.
TEST(CodecTimes, RefusesASeriesUnderAClock) {
    x::telem::Frame fr(2);
    fr.emplace(10, timed(1, 5));
    auto clock = stamps({7});
    clock.clock = 5;
    fr.emplace(5, std::move(clock));
    const auto check = [&] {
        const auto err = encode_err(fr, {5});
        ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
        EXPECT_EQ(
            err.data(),
            "frame contains extra key 5 not provided when opening the writer"
        );
    };
    check();
    fr.emplace_time(0, stamps({7}));
    check();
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

namespace {
constexpr channel::Key STAMP_KEY = 1;
constexpr channel::Key DATA_KEY = 2;

/// @returns a codec whose Core holds the channels STAMP_KEY and DATA_KEY, and answers
/// the given number of updates.
Codec retrieving_codec(const std::size_t updates) {
    return Codec(
        channel::Client(
            channel_retrieve(
                {{.key = STAMP_KEY, .data_type = x::telem::TIMESTAMP_T},
                 {.key = DATA_KEY, .data_type = x::telem::FLOAT32_T}},
                updates
            ),
            nullptr
        )
    );
}

x::telem::Frame stamp_frame() {
    return {STAMP_KEY, x::telem::Series(x::telem::Timestamp(x::telem::SECOND))};
}
}

/// @brief it should encode a channel in the data type that the update names, as a
/// codec that agrees on that type does.
TEST(CodecTests, UpdateWithNamedDataType) {
    auto named = retrieving_codec(1);
    ASSERT_NIL(
        named.update(std::vector{DATA_KEY}, nullptr, {{DATA_KEY, x::telem::UINT32_T}})
    );
    Codec agreed(std::vector{DATA_KEY}, std::vector{x::telem::UINT32_T});
    const auto frame = x::telem::Frame(
        DATA_KEY,
        x::telem::Series(std::vector<uint32_t>{7})
    );
    std::vector<uint8_t> got;
    std::vector<uint8_t> want;
    ASSERT_NIL(named.encode(frame, got));
    ASSERT_NIL(agreed.encode(frame, want));
    ASSERT_EQ(got, want);
}

/// @brief it should correctly manage the lifecycle of codecs that are temporarily
/// out of sync by using historical states.
TEST(CodecTests, OutOfSyncCodecs) {
    auto encoder = retrieving_codec(2);
    auto decoder = retrieving_codec(2);

    // Initial state - both in sync
    ASSERT_NIL(encoder.update(std::vector{STAMP_KEY}));
    ASSERT_NIL(decoder.update(std::vector{STAMP_KEY}));

    auto frame = stamp_frame();

    std::vector<uint8_t> encoded;
    ASSERT_NIL(encoder.encode(frame, encoded));
    auto decoded_frame = ASSERT_NIL_P(decoder.decode(encoded));
    assert_frames_equal(frame, decoded_frame);

    // Decoder updates but encoder doesn't - should still work with old format
    ASSERT_NIL(decoder.update(std::vector{DATA_KEY}));
    ASSERT_NIL(encoder.encode(frame, encoded));
    auto decoded_frame2 = ASSERT_NIL_P(decoder.decode(encoded));
    assert_frames_equal(frame, decoded_frame2);

    // Encoder updates - old frame should now fail
    ASSERT_NIL(encoder.update(std::vector{DATA_KEY}));
    ASSERT_OCCURRED_AS(encoder.encode(frame, encoded), x::errors::VALIDATION);

    // New frame with updated channel should work
    auto frame2 = x::telem::Frame(DATA_KEY, x::telem::Series(1.0f));
    ASSERT_NIL(encoder.encode(frame2, encoded));
    auto decoded_frame3 = ASSERT_NIL_P(decoder.decode(encoded));
    assert_frames_equal(frame2, decoded_frame3);
}

/// @brief it should reject a frame encoded with channels older than the last frame
/// decoded.
TEST(CodecTests, RejectsFrameOlderThanLastDecoded) {
    auto encoder = retrieving_codec(2);
    auto decoder = retrieving_codec(2);
    ASSERT_NIL(encoder.update(std::vector{STAMP_KEY}));
    ASSERT_NIL(decoder.update(std::vector{STAMP_KEY}));
    const auto frame = stamp_frame();
    std::vector<uint8_t> stale;
    ASSERT_NIL(encoder.encode(frame, stale));
    ASSERT_NIL(encoder.update(std::vector{STAMP_KEY, DATA_KEY}));
    ASSERT_NIL(decoder.update(std::vector{STAMP_KEY, DATA_KEY}));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(encoder.encode(frame, encoded));
    ASSERT_NIL_P(decoder.decode(encoded));
    const auto [_, err] = decoder.decode(stale);
    ASSERT_OCCURRED_AS(err, x::errors::DECODE);
    ASSERT_EQ(err.data(), "remote sent invalid sequence number 1");
}

/// @brief it should decode frames while another thread updates the codec, as a streamer
/// does when set_channels runs beside read.
TEST(CodecTests, DecodeWhileUpdating) {
    constexpr int UPDATES = 2000;
    auto encoder = retrieving_codec(1);
    auto decoder = retrieving_codec(1 + UPDATES);
    ASSERT_NIL(encoder.update(std::vector{STAMP_KEY}));
    ASSERT_NIL(decoder.update(std::vector{STAMP_KEY}));
    const auto frame = stamp_frame();
    std::vector<uint8_t> encoded;
    std::atomic updating = true;
    x::errors::Error update_err;
    std::thread updater([&] {
        for (int i = 0; i < UPDATES && !update_err; i++)
            update_err = decoder.update(std::vector{STAMP_KEY, DATA_KEY});
        updating = false;
    });
    x::telem::Frame decoded;
    x::errors::Error decode_err;
    // Each pass decodes the next frame of the stream, since the first frame of a state
    // declares its types once.
    do {
        if (const auto err = encoder.encode(frame, encoded); err) {
            decode_err = err;
            break;
        }
        std::tie(decoded, decode_err) = decoder.decode(encoded);
    } while (updating && !decode_err);
    updater.join();
    ASSERT_NIL(update_err);
    ASSERT_NIL(decode_err);
    assert_frames_equal(frame, decoded);
}
}
